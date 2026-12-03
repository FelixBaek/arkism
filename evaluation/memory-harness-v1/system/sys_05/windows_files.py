"""Local NTFS file operations for the SYS-05 measurement tools."""
import contextlib
import ctypes
from ctypes import wintypes
import msvcrt
import ntpath
import os
from pathlib import PureWindowsPath
import secrets
import time

kernel = ctypes.WinDLL("kernel32", use_last_error=True)
create = kernel.CreateFileW
create.argtypes = (wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, ctypes.c_void_p,
                   wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE)
create.restype = wintypes.HANDLE
info = kernel.GetFileInformationByHandleEx
info.argtypes = (wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD)
set_info = kernel.SetFileInformationByHandle
set_info.argtypes = info.argtypes
close = kernel.CloseHandle
close.argtypes = (wintypes.HANDLE,)
INVALID = ctypes.c_void_p(-1).value
OPEN_REPARSE_POINT = 0x00200000
BACKUP_SEMANTICS = 0x02000000
DIRECTORY = 0x10
REPARSE_POINT = 0x400


def opened(path, access, disposition, flags):
    # Deny shared write and delete while inspecting or using the object.
    deadline = time.monotonic() + 1
    while True:
        handle = create(path, access, 1, None, disposition, flags | OPEN_REPARSE_POINT, None)
        if handle != INVALID:
            return handle
        error = ctypes.get_last_error()
        if error != 32 or time.monotonic() >= deadline:  # ERROR_SHARING_VIOLATION
            raise ctypes.WinError(error)
        time.sleep(0.02)


def checked_attributes(handle, directory):
    attributes = (wintypes.DWORD * 2)()
    if not info(handle, 9, attributes, ctypes.sizeof(attributes)):  # FileAttributeTagInfo
        raise ctypes.WinError(ctypes.get_last_error())
    if attributes[0] & REPARSE_POINT:
        raise OSError("reparse point")
    if bool(attributes[0] & DIRECTORY) != directory:
        raise ValueError("unsafe_path")


@contextlib.contextmanager
def pinned_path(path):
    if not isinstance(path, str) or len(path.encode("utf-8")) > 4096:
        raise ValueError("unsafe_path")
    path = path.replace("/", "\\")
    drive, tail = ntpath.splitdrive(path)
    if len(drive) != 2 or drive[0] not in "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" or drive[1] != ":" or not tail.startswith("\\"):
        raise ValueError("unsafe_path")
    parts = tail[1:].split("\\")
    is_reserved = getattr(ntpath, "isreserved", lambda name: PureWindowsPath(name).is_reserved())
    for name in parts:
        if (not name or name.endswith((" ", ".")) or is_reserved(name)
                or any(ord(c) < 32 or c in '<>:"|?*' for c in name)):
            raise ValueError("unsafe_path")
    parent = drive + "\\"
    with contextlib.ExitStack() as stack:
        for name in parts:
            handle = opened(parent, 0x80, 3, BACKUP_SEMANTICS)
            stack.callback(close, handle)
            checked_attributes(handle, True)
            parent = ntpath.join(parent, name)
        yield parent


def stream_handle(handle, flags, mode):
    try:
        fd = msvcrt.open_osfhandle(handle, flags | os.O_BINARY)
    except BaseException:
        close(handle)
        raise
    return os.fdopen(fd, mode)


def read_raw(path, limit):
    with pinned_path(path) as leaf:
        handle = opened(leaf, 0x80000000, 3, BACKUP_SEMANTICS)
        try:
            checked_attributes(handle, False)
        except BaseException:
            close(handle)
            raise
        with stream_handle(handle, os.O_RDONLY, "rb") as stream:
            return stream.read(limit + 1)


def publish_new(path, raw):
    with pinned_path(path) as leaf:
        temporary = ntpath.join(ntpath.dirname(leaf), ".sys05-" + secrets.token_hex(16))
        # GENERIC_WRITE | DELETE, CREATE_NEW. Keep exclusive control of the
        # temporary name until the *same handle* has published or removed it.
        handle = opened(temporary, 0x40010000, 1, 0)
        with stream_handle(handle, os.O_WRONLY, "wb") as stream:
            try:
                stream.write(raw)
                stream.flush()
                os.fsync(stream.fileno())
                encoded = leaf.encode("utf-16-le")

                class Rename(ctypes.Structure):
                    _fields_ = [("replace", wintypes.BOOLEAN), ("root", wintypes.HANDLE),
                                ("length", wintypes.DWORD), ("name", ctypes.c_byte * (len(encoded) + 2))]

                rename = Rename()
                rename.length = len(encoded)
                ctypes.memmove(ctypes.addressof(rename) + Rename.name.offset, encoded, len(encoded))
                if not set_info(handle, 3, ctypes.byref(rename), ctypes.sizeof(rename)):
                    raise ctypes.WinError(ctypes.get_last_error())
            except BaseException:
                delete = wintypes.BOOLEAN(True)
                if not set_info(handle, 4, ctypes.byref(delete), ctypes.sizeof(delete)):
                    raise ctypes.WinError(ctypes.get_last_error())
                raise
