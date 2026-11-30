// Accept a GitHub contents path (owner/repo/folder/SKILL.md). No local data
// or Arkism credentials are sent; the comparison takes place in the client.
export async function compareSkillFile(location, expectedHash, request = fetch) {
  const [owner, repo, ...path] = location.trim().split("/");
  const validRepo = /^[A-Za-z0-9][A-Za-z0-9-]*$/.test(owner) && /^[\w.-]+$/.test(repo || "") && repo !== "." && repo !== "..";
  const validPath = path.at(-1) === "SKILL.md" && path.every(part => part && part !== "." && part !== ".." && !/[\\\p{Cc}]/u.test(part));
  if (!validRepo || !validPath) throw new Error("소유자/저장소/폴더/SKILL.md 형식으로 입력하세요.");
  if (!/^[a-f0-9]{64}$/i.test(expectedHash)) throw new Error("이 버전에는 파일 비교에 필요한 지문이 없어요.");
  const encodedPath = path.map(encodeURIComponent).join("/");
  const res = await request(`https://api.github.com/repos/${owner}/${repo}/contents/${encodedPath}`, {
    credentials: "omit", referrerPolicy: "no-referrer", redirect: "error", cache: "no-store",
    signal: AbortSignal.timeout(15000)
  });
  if (!res.ok) throw new Error(`GitHub 파일을 확인하지 못했어요 (HTTP ${res.status}).`);
  const file = await res.json();
  if (file.type !== "file" || file.encoding !== "base64" || typeof file.content !== "string" || file.size > 1048576) {
    throw new Error("GitHub에서 비교 가능한 파일을 받지 못했어요.");
  }
  const bytes = Uint8Array.from(atob(file.content), c => c.charCodeAt(0));
  if (bytes.length !== file.size) throw new Error("파일 크기가 일치하지 않아요.");
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(hash, b => b.toString(16).padStart(2, "0")).join("") === expectedHash.toLowerCase();
}
