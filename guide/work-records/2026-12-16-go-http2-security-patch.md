# Update Go and golang.org/x/net for the HTTP/2 security fixes

Task: PR #548 and #731 CI security follow-up
Research: none
Why: The pinned vulnerability checker stopped the Go job on every open pull request on GO-2026-7049, GO-2026-7051 and GO-2026-7052, HTTP/2 issues in Go's net/http and in golang.org/x/net that the code reaches through its HTTP clients and servers. The job used Go 1.27.4 and golang.org/x/net v0.61.0; the checker names Go 1.27.5 and golang.org/x/net v0.64.0 as the fixed versions.
Changed: Raised the go.mod Go version from 1.27.4 to 1.27.5 and golang.org/x/net from v0.61.0 to v0.64.0. `go get` also raised the golang.org/x modules that v0.64.0 requires: crypto v0.60.0, sync v0.25.0, sys v0.50.0 and text v0.44.0. The check, coverage, lint and release workflows already read the Go version from go.mod through setup-go's go-version-file setting, so no second pin changed. `go mod tidy` was not run, so no unrelated module was added.
Verified: The official Go 1.27.5 windows/amd64 archive matched the SHA-256 published on go.dev. With that toolchain, `go build ./...` and `go vet ./internal/host/...` reported nothing, and the pinned CI command `go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...` reported "No vulnerabilities found." `go test -count=1 ./...` ran on this Windows machine twice, on plain main with Go 1.27.4 and on this change with Go 1.27.5: both runs failed the same 186 tests, an identical list, all tied to this machine (Python fixtures, symlink privilege, file permissions). No test changed result with the upgrade.
Limits: These are local Windows checks, not a completed CI rerun. No PostgreSQL workload, race run, release build or installer was run locally; on main the Go job has skipped its race and Postgres tests since govulncheck started failing, so this pull request's CI is their first run since then.

## 한국어 기록

열린 PR의 Go 검사가 모두 GO-2026-7049·7051·7052 때문에 멈췄다. 모두 Go net/http와 golang.org/x/net의 HTTP/2 문제다. 공식 수정 버전인 Go 1.27.5와 golang.org/x/net v0.64.0으로 올렸고, x/net이 요구하는 다른 golang.org/x 모듈도 함께 올라갔다. 워크플로는 go.mod의 Go 버전을 그대로 읽기 때문에 다른 곳은 바꾸지 않았다.

검증: 공식 Go 1.27.5 압축 파일의 SHA-256이 go.dev 공개 값과 같았다. 그 툴체인으로 `go build ./...`, `go vet ./internal/host/...`, CI와 같은 `govulncheck@v1.9.0 ./...`를 돌렸고 취약점이 없다고 나왔다. `go test ./...`를 이 Windows PC에서 main(Go 1.27.4)과 이 변경(Go 1.27.5)으로 두 번 돌렸고, 실패한 186개 테스트 목록이 똑같았다(모두 이 PC 환경 탓).
한계: Windows에서 돌린 로컬 검사이며 CI 전체 재실행이 아니다.
