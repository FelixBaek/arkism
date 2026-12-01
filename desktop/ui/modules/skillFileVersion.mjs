const fileLimit = 1048576;
const invalidLocation = () => new Error("GitHub 파일 주소 또는 소유자/저장소/폴더/SKILL.md 형식으로 입력하세요.");

function fileLocation(value) {
  const link = value.startsWith("https://github.com/");
  let parts;
  if (link) {
    // Strip the GitHub page query and line anchor. Decode each path component once.
    try { parts = value.slice("https://github.com/".length).split(/[?#]/, 1)[0].split("/").map(decodeURIComponent); }
    catch { throw invalidLocation(); }
  } else parts = value.split("/");
  const [owner, repo, ...path] = parts;
  const validRepo = /^[A-Za-z0-9][A-Za-z0-9-]*$/.test(owner) && /^[\w.-]+$/.test(repo || "") && repo !== "." && repo !== "..";
  const validPath = path.at(-1) === "SKILL.md" && path.every(part => part && part !== "." && part !== ".." && !/[/\\\p{Cc}]/u.test(part));
  if (!validRepo || !validPath || (link && (path[0] !== "blob" || path.length < 3))) throw invalidLocation();
  if (link) {
    // GitHub resolves the ref/path boundary, including branch names containing slashes.
    return { raw: true, url: `https://raw.githubusercontent.com/${owner}/${repo}/${path.slice(1).map(encodeURIComponent).join("/")}` };
  }
  return { raw: false, url: `https://api.github.com/repos/${owner}/${repo}/contents/${path.map(encodeURIComponent).join("/")}` };
}

// Only a full commit ID gives an unambiguous boundary between the ref and the file path.
export function defaultBranchComparison(location) {
  const match = /^(https:\/\/github\.com\/[^/]+\/[^/]+\/blob\/)[0-9a-f]{40}(\/.+)$/i.exec(location);
  if (!match) return "";
  try { fileLocation(location); } catch { return ""; }
  return match[1] + "HEAD" + match[2];
}

async function readRawFile(response) {
  const reader = response.body.getReader();
  const chunks = [];
  let size = 0;
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > fileLimit) {
        await reader.cancel();
        throw new Error("GitHub에서 비교 가능한 파일을 받지 못했어요.");
      }
      chunks.push(value);
    }
  } finally { reader.releaseLock(); }
  return new Uint8Array(await new Blob(chunks).arrayBuffer());
}

export async function compareSkillFile(location, expectedHash, request = fetch) {
  const file = fileLocation(location.trim());
  if (!/^[a-f0-9]{64}$/i.test(expectedHash)) throw new Error("이 버전에는 파일 비교에 필요한 지문이 없어요.");
  const res = await request(file.url, {
    credentials: "omit", referrerPolicy: "no-referrer", redirect: "error", cache: "no-store",
    signal: AbortSignal.timeout(15000)
  });
  if (!res.ok) throw new Error(`GitHub 파일을 확인하지 못했어요 (HTTP ${res.status}).`);
  let bytes;
  if (file.raw) bytes = await readRawFile(res);
  else {
    const data = await res.json();
    if (data.type !== "file" || data.encoding !== "base64" || typeof data.content !== "string" || data.size > fileLimit) {
      throw new Error("GitHub에서 비교 가능한 파일을 받지 못했어요.");
    }
    bytes = Uint8Array.from(atob(data.content), c => c.charCodeAt(0));
    if (bytes.length !== data.size) throw new Error("파일 크기가 일치하지 않아요.");
  }
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(hash, b => b.toString(16).padStart(2, "0")).join("") === expectedHash.toLowerCase();
}
