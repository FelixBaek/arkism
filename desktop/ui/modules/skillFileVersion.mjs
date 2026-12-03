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
  if (!res.ok) throw Object.assign(new Error(`GitHub 파일을 확인하지 못했어요 (HTTP ${res.status}).`), { status: res.status });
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

// A missing old path can be a rename. Confirm the new file's actual bytes before reporting a match.
export async function compareDefaultSkillFile(location, digest, request = fetch) {
  const current = defaultBranchComparison(location);
  if (!current) throw invalidLocation();
  try {
    return { same: await compareSkillFile(current, digest, request) };
  } catch (error) {
    if (error.status !== 404) throw error;
    const raw = new URL(fileLocation(location).url);
    const [owner, repo, commit, ...segments] = raw.pathname.slice(1).split("/").map(decodeURIComponent);
    const response = await request(`https://api.github.com/repos/${owner}/${repo}/compare/${commit}...HEAD?per_page=1`, {
      credentials: "omit", referrerPolicy: "no-referrer", redirect: "error", cache: "no-store", signal: AbortSignal.timeout(15000)
    });
    if (!response.ok) throw error;
    const comparison = JSON.parse(new TextDecoder().decode(await readRawFile(response)));
    const moves = Array.isArray(comparison.files) && comparison.files.filter(f => f.status === "renamed" && f.previous_filename === segments.join("/"));
    if (!moves || moves.length !== 1 || typeof moves[0].filename !== "string") throw error;
    const relocated = moves[0].filename;
    const next = `https://github.com/${owner}/${repo}/blob/HEAD/` + relocated.split("/").map(encodeURIComponent).join("/");
    return { same: await compareSkillFile(next, digest, request), relocated };
  }
}

// Compare two Git trees so a script-only change is visible even when SKILL.md matches.
export async function compareUpstreamFolder(location, request = fetch) {
  if (!defaultBranchComparison(location)) throw invalidLocation();
  const raw = new URL(fileLocation(location).url);
  const [owner, repo, commit, ...segments] = raw.pathname.slice(1).split("/").map(decodeURIComponent);
  const folder = segments.slice(0, -1).join("/");
  async function filesAt(ref) {
    const spec = folder ? ref + ":" + folder : ref;
    const response = await request("https://api.github.com/repos/" + owner + "/" + repo + "/git/trees/" + encodeURIComponent(spec) + "?recursive=1", {
      credentials: "omit", referrerPolicy: "no-referrer", redirect: "error", cache: "no-store", signal: AbortSignal.timeout(15000)
    });
    if (!response.ok) throw new Error(`GitHub 파일을 확인하지 못했어요 (HTTP ${response.status}).`);
    const data = JSON.parse(new TextDecoder().decode(await readRawFile(response)));
    if (data.truncated !== false || !Array.isArray(data.tree) || !/^[a-f0-9]{40}$/.test(data.sha)) throw new Error("원본 폴더의 전체 파일 목록을 확인하지 못했어요.");
    const files = new Map();
    for (const entry of data.tree) {
      if (entry.type === "tree") continue;
      if (!["commit", "blob"].includes(entry.type) || typeof entry.path !== "string" || !entry.path || files.has(entry.path) ||
          !/^[0-7]{6}$/.test(entry.mode) || !/^[a-f0-9]{40}$/.test(entry.sha)) throw new Error("원본 폴더의 전체 파일 목록을 확인하지 못했어요.");
      files.set(entry.path, entry.mode + ":" + entry.sha);
    }
    return files;
  }
  const [before, after] = await Promise.all([filesAt(commit), filesAt("HEAD")]);
  const changes = [];
  for (const path of [...new Set([...before.keys(), ...after.keys()])].sort((left, right) => left.localeCompare(right, "en"))) {
    if (before.get(path) === after.get(path)) continue;
    const status = !before.has(path) ? "추가" : !after.has(path) ? "삭제" : "변경";
    changes.push({path, status});
  }
  return {count: after.size, changes};
}
