# 서버에 설치하기

여러 PC가 같은 기억을 써야 할 때만 서버가 필요해요. 혼자 한 PC에서 쓰면 [처음 시작하기](start.ko.md)의 **이 PC에서 쓰기**로 충분해요.

앱은 SSH 주소 하나로 서버에 붙어요. 서버에서 따로 포트를 열 필요는 없어요. 대신 서버에 **Arkism이 설치돼 켜져 있어야** 해요. [릴리스](https://github.com/FelixBaek/arkism/releases)마다 리눅스 서버용 묶음(`arkism-server-<버전>-linux-<amd64 또는 arm64>.tar.gz`)이 있고, 소스에서 빌드해도 돼요. DB와 서비스 등록은 아래처럼 직접 해요. 자세한 설정값은 영어 안내 [Server mode](server.md)에 있어요.

## 서버에서 할 일

1. Postgres 17과 pgvector를 준비하고, 역할 두 개를 만들어요. `arkism_init`은 스키마를 만들고, `arkism_app`은 API와 작업자가 써요. 빈 데이터베이스를 만들고 거기에 접속해 [`tools/roles.sql`](../tools/roles.sql)을 한 번 실행하면 돼요. 명령은 [Install by hand](server.md#install-by-hand)에 있어요.
2. `arkism_init` 연결로 스키마를 만들어요.

   ```bash
   export MEMORY_DATABASE_URL='postgres://arkism_init:비밀번호@127.0.0.1:5432/arkism?sslmode=disable'
   go run ./cmd/memoryd --init-db
   go run ./cmd/memoryd --check-indexes
   ```

3. 주인 토큰과 작업자 토큰을 만들고 등록해요. 토큰은 90일 안에 만료되니 그 전에 새로 만들어요. 방법은 [토큰 안내](principal-tokens.md)에 있어요. 프로젝트를 더 만들면 두 토큰을 그 프로젝트에도 등록해요. 작업자가 빠지면 기억은 저장되지만 뜻으로 찾을 수 없고, 지운 기록을 마저 지우는 일 같은 뒤쪽 작업도 멈춰 있어요.
4. `MEMORY_DATABASE_URL`을 `arkism_app` 연결로 바꾼 설정 파일을 만들고, API(`memoryd`)와 작업자(`memoryd --worker`)를 켜요. 계속 켜 두려면 각각 systemd 서비스로 등록해요.
5. `arkism` 도구를 설치하고 주인 토큰을 SSH 사용자만 읽게 저장해요.

   ```bash
   go build -o arkism ./cmd/arkism
   sudo install -d /srv/arkism/bin /srv/arkism/config
   sudo install -m 0755 arkism /srv/arkism/bin/arkism
   printf '%s\n' '주인-토큰' | sudo tee /srv/arkism/config/owner.token >/dev/null
   sudo chown "$USER" /srv/arkism/config/owner.token
   sudo chmod 0600 /srv/arkism/config/owner.token
   ```

6. `/srv/arkism/bin/arkism connect-info`가 접속 정보를 JSON으로 보여 주면 접속 준비가 끝났어요.
7. 대화에서 기억을 뽑고 앱에 상태를 알려 주는 [예약 작업](#예약-작업-켜기)을 켜요.
8. 앱의 AI 도움과 전문가의 답을 맡는 [모델 실행기](#모델-실행기-켜기)를 켜요.

API가 `http://127.0.0.1:8091`이 아닌 곳에 열려 있으면(예: Docker 설치에서 다른 포트로 연 경우) `/srv/arkism/config/client.env`에 한 번 적어 두세요. 앱은 SSH로 `arkism`을 실행할 때 셸 설정 파일을 읽지 않으므로, 이 파일이 없으면 "서버를 읽을 수 없음"으로 실패해요. 환경 변수가 있으면 그 값이 먼저예요.

```bash
printf '%s\n' 'ARKISM_URL=http://127.0.0.1:18091' | sudo tee /srv/arkism/config/client.env >/dev/null
```

이미 설치한 서버를 직접 올릴 때는 DB를 백업하고 **새** 바이너리로 `memoryd --init-db`를 먼저 돌려요. 앱의 **서버 업데이트** 버튼은 DB 변경이 필요하면 아무것도 바꾸지 않고 멈춘 뒤, 서버에 남겨 둔 새 `memoryd`의 위치를 `needs_migration`으로 알려 줘요. 그 파일로 `--init-db`를 돌리고 바로 다시 업데이트하세요([When the update needs a database migration](server.md#when-the-update-needs-a-database-migration)). AI 정리·주제 요약·물어보기·파일 추출은 서버 모델 설정이, 웹훅은 `MEMORY_SESSION_ARCHIVE_KEY`나 `MEMORY_WEBHOOK_KEY`가 있어야 해요. 토큰에 권한을 하나씩 적었다면 새 권한도 더해요. 자세한 목록은 [Upgrade to the memory review features](server.md#upgrade-to-the-memory-review-features)에 있어요.

### 예약 작업 켜기

훅은 대화를 서버의 대기열에 넣고, 에이전트를 쓰는 동안에만 분석을 깨워요. 나머지는 아래 명령을 정해진 간격으로 돌려야 해요. **이 PC에서 쓰기**에서는 앱이 켜져 있는 동안 직접 돌리니 따로 할 일이 없어요.

| 타이머 | 명령 | 간격 | 꺼져 있으면 |
| --- | --- | --- | --- |
| `arkism-capture@에이전트.timer` | `arkism capture drain` | 1분 | 마지막 대화는 다음에 에이전트를 쓸 때까지 기다리고, 7일이 지나면 버려져요. |
| `arkism-agents.timer` | `arkism agents sync` | 1분 | MCP·플러그인 스위치가 적용되지 않고, 앱에 에이전트·모델·코드 리뷰·마지막 분석이 나오지 않아요. |
| `arkism-reflect.timer` | `arkism capture reflect` | 3시간 | 끝난 대화에서 교훈을 뽑지 않아요. |
| `arkism-hourly.timer` | `arkism capture review`, `usage-index --execute`, `session-archive expire --execute`, `skill-checks scan` | 1시간 | 후보의 위험도, 사용량, 원문 정리, 스킬 점수가 새로 나오지 않아요. 기억이 나온 대화를 에이전트 기록에서 다시 가져오지도 않아요. |
| `arkism-daily.timer` | `arkism maintain run`, `arkism digests run` | 하루 | 정리 제안과 주제 요약이 나오지 않아요. |
| `arkism-logs@에이전트.timer` | `arkism capture logs`, `arkism capture drain` | 1분 | 서버에서 직접 쓰는 Gemini CLI·Grok·DeepSeek의 대화를 모으지 않아요. |

예시 파일은 [`deploy/systemd/user/`](../deploy/systemd/user/)에 있어요. 앱이 접속하는 SSH 사용자로 켜요. `arkism-capture@` 타이머는 PC에서 쓰는 에이전트마다 하나씩 켜요(`claude_code`, `codex`, `zcode`, `hermes`, `antigravity`). Gemini CLI·Grok·DeepSeek는 훅이 없어서 대화 기록 파일을 읽어 모아요. 서버에서 직접 쓴다면 `arkism-logs@gemini.timer`(또는 `grok`, `deepseek`)를 켜요. PC에서 쓰는 이 셋의 대화는 **이 PC에서 쓰기**에서만 모으고, 서버에 연결한 PC에서는 모으지 않아요. Antigravity는 훅으로 내가 쓴 말만 모아요. 대화 기록의 형식이 공개돼 있지 않아서 에이전트의 답은 모으지 않아요.

```bash
sudo install -d -m 0700 -o "$USER" /srv/arkism/session-inbox   # PC가 보내는 대화 원문
mkdir -p ~/.config/systemd/user
cp deploy/systemd/user/* ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now arkism-agents.timer arkism-reflect.timer arkism-hourly.timer arkism-daily.timer \
  arkism-capture@claude_code.timer arkism-capture@codex.timer
sudo loginctl enable-linger "$USER"                            # 로그아웃해도 계속 돌아요
```

앱의 **설정 › 더 보기 › 역할별 모델**에서 고른 모델이 기억 추출(`drain`)과 반성·검토(`reflect`, `review`, `maintain`)를 맡아요. Codex, Gemini CLI, Antigravity 모델도 고를 수 있어요. 서버에 연결한 PC의 대화도 서버에서 분석하니, 그 프로그램에는 PC가 아니라 서버에서 이 SSH 사용자로 로그인해요. Antigravity는 `agy login --no-browser`를 실행해 나온 주소를 브라우저에서 열고, 받은 코드를 붙여 넣으면 돼요. 개인 Google 계정은 이제 Gemini CLI가 아니라 Antigravity에서 써요. Google이 Gemini를 막은 지역의 서버라면 앱이 그렇게 알려 주고 기본 모델이 대신 일해요.

`arkism capture review`는 전용 토큰이 있어야 해요. 토큰 만들기와 그 밖의 예약 작업(백업, 오래된 접근 기록 지우기 등), 서버에서 직접 쓰는 에이전트 연결은 [Scheduled jobs](server.md#scheduled-jobs)에 있어요.

`arkism agents sync`는 프로그램으로 켜는 MCP 서버를 하루에 한 번 켜서 도구 목록을 묻고 다시 꺼요. 켜지지 않는 서버는 한 시간마다 다시 물어봐요. 앱은 답을 받은 서버만 **정상**이라고 하고, 켜지지 않은 서버는 이유를 알려 줘요. 주소로 연결하는 서버처럼 확인하지 않은 서버는 **켜짐**이에요. 프로그램은 타이머 파일의 `PATH`에서 찾아요. `~/.nvm`이나 `~/.cargo/bin`처럼 다른 곳에 설치했다면 에이전트의 MCP 설정에 전체 경로를 적거나 `PATH`를 늘려 주세요.

### 모델 실행기 켜기

`arkism crew providers watch`는 워크플로우 단계가 아닌 모델 요청을 모두 맡아요. 앱의 AI 도움, 전문가 한 명에게 하는 질문(앱, 디스코드 채널, [외부 실행기](agent-backends.md)에서 일하는 전문가의 `@이름`), 모델 시험, **설정 › 에이전트**의 계정·한도·키가 여기에 들어가요. 꺼져 있으면 요청이 10분을 기다린 뒤 실패하고, 앱은 서버의 모델 실행기가 꺼져 있다고 알려 줘요. **이 PC에서 쓰기**에서는 앱이 직접 켜니 할 일이 없어요.

앱이 접속하는 SSH 사용자로 켜요. 그 사용자가 로그인해 둔 에이전트 CLI를 쓰기 때문이에요. 서버는 서비스 토큰으로 보낸 답만 받고 주인 토큰의 답은 받지 않으니, 전용 토큰을 하나 만들어요. `MEMORY_DATABASE_URL`은 `arkism_init` 연결이어야 해요.

```bash
install -d -m 700 ~/.config/arkism
go run ./cmd/memory-principal --generate-token-file ~/.config/arkism/crew-runner.token
MEMORY_PRINCIPAL_TOKEN="$(cat ~/.config/arkism/crew-runner.token)" go run ./cmd/memory-principal \
  --principal crew-runner --role service --organization default --project default --actions '*'

mkdir -p ~/.config/systemd/user
cp deploy/systemd/user/arkism-providers.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now arkism-providers.service
sudo loginctl enable-linger "$USER"                            # 로그아웃해도 계속 돌아요
```

`arkism-providers.service`는 토큰 파일을 `ARKISM_CREW_TOKEN_FILE`로 정해요. 하지 못한 일은 `journalctl --user -u arkism-providers`에서 볼 수 있어요. 워크플로우와 팀 회의를 돌리는 `arkism-crew serve`, 디스코드 봇 `arkism discord run`은 따로 켜요([Host tools and systemd](server.md#host-tools-and-systemd)).

### OpenCode Go 모델로 서버 작업 돌리기

서버에 Claude Code 같은 에이전트 CLI가 없어도 OpenCode Go 키 하나로 서버 쪽 모델 작업을 돌릴 수 있어요. OpenCode Go는 Responses 방식으로 답하고, 대화 id 헤더가 없으면 거절해요(`MissingSessionID`). Arkism은 모든 호출에 `User-Agent: arkism/<버전>`과 `x-opencode-session`(세션 id를 해시한 값, id 자체는 아님)을 붙여 보내요.

API와 작업자(반성·위키·AI 정리)에는 아래를 넣어요. 키는 `.env`가 아니라 0600 파일이나 컨테이너 시크릿에 두세요.

```sh
SKILL_LLM_BASE_URL=https://opencode.ai/inference/go/openai/v1
SKILL_LLM_PROTOCOL=responses
SKILL_LLM_MODEL=gpt-6-luna
SKILL_LLM_API_KEY_FILE=/run/secrets/opencode-go.key
ARKISM_WIKI=on
```

PC의 훅 작업을 서버에서 처리하는 기억 추출과 반성, AI 검토는 SSH로 실행되는 `arkism capture`가 맡아요. 셸 설정을 읽지 않으니 `/srv/arkism/config/client.env`에 적어요. 키 파일은 SSH 사용자만 읽게(0600) 둬요.

```sh
ARKISM_CAPTURE_MODEL=openai-compatible:gpt-6-luna
ARKISM_REFLECT_MODEL=openai-compatible:gpt-6-luna
ARKISM_REVIEW_PROVIDER=openai-compatible
ARKISM_REVIEW_PROTOCOL=responses
ARKISM_REVIEW_BASE_URL=https://opencode.ai/inference/go/openai/v1
ARKISM_REVIEW_MODEL=gpt-6-luna
ARKISM_REVIEW_API_KEY_FILE=/srv/arkism/config/opencode-go.key
ARKISM_REVIEW_FALLBACK_MODEL=
```

모델이 정해진 JSON 모양으로 답하지 않거나, 답을 거절하거나, 제시간에 답하지 않으면 한 시간 반쯤에 걸쳐 다섯 번까지 다시 시도하고, 그래도 안 되면 실패로 남겨요(`arkism doctor --fix`로 다시 넣어요). 서버나 모델에 연결할 수 없거나 키·로그인·사용 한도가 문제면 시도 횟수를 쓰지 않고 풀릴 때까지 기다려요. 이때 서버의 claude CLI가 대신 답하게 하려면 `ARKISM_REVIEW_FALLBACK_MODEL`에 모델 이름(예: `haiku`)을 적어요. 추출·반성·검토에 모두 쓰이고, 비워 두면 기다려요. 기다리는 대화는 7일 뒤에 지워져요. `arkism doctor`가 보내지 못하는 대화가 있는지, 얼마나 기다렸는지 알려 줘요. 추측한 답을 기억으로 남기지 않아요. 자세한 내용은 [OpenCode Go](server.md#opencode-go)에 있어요.

## PC에서 할 일

1. 이 PC의 터미널에서 `ssh 사용자@서버주소`로 접속되는지 먼저 확인해요. SSH 키를 쓰면 비밀번호를 묻지 않아요. 비밀번호로도 연결할 수 있고, 그 비밀번호는 PC의 키체인에 저장돼요.
2. 앱의 **서버에 SSH로 연결**에서 **서버 주소**에 `사용자@서버주소`를 넣고 **연결하기**를 눌러요. 포트·키 파일·비밀번호는 **자세히**를 열어 넣어요.
3. 처음 보는 서버면 서버 지문을 확인하는 창이 떠요. 서버 관리자에게 받은 지문과 같을 때만 승인해요.

에이전트도 같은 SSH로 서버의 Arkism 도구를 써요. PC가 잠들거나 서버가 다시 켜져 연결이 끊기면 스스로 다시 붙으니 에이전트를 다시 시작하지 않아도 돼요. 붙는 동안 부른 도구는 20초쯤 기다린 뒤 "연결되지 않아 실행하지 못했습니다"라고 답해요. 연결이 끊길 때 이미 보낸 호출은 반복하지 않아요. 실행됐을 수 있다고 답하니, 다시 부르기 전에 결과를 먼저 확인하세요. 서버가 로그인을 거부하거나 서버의 호스트 키가 바뀌면 더 시도하지 않고 그렇게 답해요. 그때는 앱에서 서버에 다시 연결하세요.

### 서버가 제때 답하지 않을 때

`remember`, `save_work`, `record_skill_usage`는 서버가 저장할 때까지 40초를 기다려요. 읽는 일과 `record_memory_usage`의 각 단계는 15초를 기다려요. 이 네 가지 저장은 여러 개를 한꺼번에 불러도 부른 뒤 50초쯤 안에 답해요. 그때까지 서버의 답이 없거나 서버가 바쁘다고 하면(HTTP 502·503·504) 에이전트의 MCP 서버가 도는 컴퓨터의 대기열에 넣어요. 에이전트에는 저장됐는지 아직 모른다고 알려 줘요. 처음 보낸 것과 똑같은 요청을 다시 보내니, 서버가 이미 저장했어도 기억이 두 개가 되지 않아요. 400·403·409처럼 서버가 거부한 것은 대기열에 넣지 않아요. 같은 작업의 먼저 저장한 내용이 대기열에 있으면 다음 `save_work`도 그 뒤에 넣어요. 그래서 새 내용이 마지막에 남아요.

이 대기열은 컴퓨터에서 도는 MCP 서버(`arkism skill-router`, SSH로 쓰는 것도 포함)에만 있어요. [원격 MCP](../docs/guides/remote-mcp.md)(`arkism skill-router --http`)에는 없어요. 거기서는 호출이 실패하고 아무것도 남지 않으니 에이전트가 다시 불러야 해요.

대기열은 에이전트가 켜져 있는 동안 저절로 보내요. 15초, 30초, 1분, 2분 뒤에, 그다음부터는 5분마다 다시 보내요. 다른 호출이 되거나 에이전트를 새로 켜면 바로 보내요. 에이전트가 여럿이어도 한 번에 하나만 보내요. 서버 주소가 바뀌거나 에이전트의 토큰 파일에 새 토큰을 넣어도 이어서 보내요. 둘 다 바뀌면 `arkism sync`나 옛 설정을 가진 에이전트가 보낼 때까지 남아 있어요.

- `router_status`는 기다리는 건수(`queued_writes`), 그 이유(`queued_error`, 예: 토큰이 거부되면 `http_401`), 서버가 받지 않은 건수(`rejected_writes`)를 에이전트에 알려 줘요. `waiting_for_review`는 사람의 검토를 기다리는 기억이 모두 몇 건인지예요. 새 기억이 검토를 기다리게 되면 `remember`도 이 건수를 말해요. 토큰에 공간의 건수를 볼 권한이 없으면 나오지 않아요.
- `arkism doctor`는 둘을 가장 오래된 것의 나이와 함께 주의로 보여 줘요. 내용은 보여 주지 않아요. 서버를 쓰는 PC에서는 서버의 것도 함께 알려 줘요.
- `arkism sync`는 대기열을 바로 보내요. `ARKISM_AGENT`처럼 에이전트마다 다른 설정으로 넣은 것도 보내고, 서버가 받지 않은 이유를 보여 줘요. **이 PC** 모드에서는 켜져 있는 앱의 주소와 토큰을 써요. 옛 대기열에만 적힌 이 컴퓨터의 다른 주소로는 보내지 않아요. `arkism sync --clear-rejected`는 받지 않은 것을 지워요.

서버에서 `arkism doctor`는 에이전트 설정이 서버의 프로그램을 바로 시작하거나 앞에 `env 이름=값`을 붙여 시작하면 연결된 것으로 봐요. `/srv/arkism/bin/arkism`, doctor를 시작한 `arkism.bin` 옆의 스크립트, `ARKISM_SERVER_BIN`에 적은 경로를 모두 알아봐요. Hermes Agent, Codex, Grok에서 꺼 둔 항목(`enabled: false`)은 주의로 알려 줘요. 설정에 Arkism이 한 번도 없던 에이전트는 주의로만 알려 주고, 서버에서는 `--fix`가 에이전트 설정을 바꾸지 않아요.

## 브라우저에서 열기

Windows 설치판에서 **이 PC에서 쓰기**로 실행하면 브라우저에서도 같은 기억과 스킬을 열 수 있어요. `%LOCALAPPDATA%\dev.arkism.desktop\runtime\agents.json`의 `url`에 `/app/`을 붙여 이 PC의 브라우저에서 열고, 선택한 저장 폴더의 `owner.token`으로 로그인하세요. 포트는 PC마다 다를 수 있어요.

별도 서버에서 브라우저 화면을 제공하려면 다음 단계를 따르세요.

1. 화면을 한 번 빌드해요: `npm ci --prefix desktop/frontend --no-audit --no-fund && node desktop/frontend/build.cjs` (결과: `desktop/ui-dist`).
2. 그 폴더를 서버에 복사하고 `memoryd`에 `ARKISM_WEB_UI_DIR=/srv/arkism/web-ui`를 넣은 뒤 다시 시작해요. 이제 `GET /`는 `/app/`으로 넘어가요. 빌드한 폴더가 아니면(`.arkism-frontend-output` 파일이 없으면) `memoryd`가 시작하지 않아요. 테스트 파일이 든 소스 폴더를 실수로 내보내지 않게 하려는 거예요.
3. 내부망에서 `memoryd`에 닿게 해요(`--listen` 또는 TLS 리버스 프록시). 인터넷에는 [공개 모드](public-mode.md)로 TLS 뒤에서만 여세요. 공개 모드는 공개 주소에 화면을 보여 주지 않아요.
4. `http://서버주소:8091/app/`을 열고 Arkism 접속 토큰을 붙여 넣어요. 토큰은 그 탭에만 남고(세션 저장소), Bearer 헤더로만 보내요. `/v1` 권한 검사는 그대로예요.

SSH 연결, 이 PC에서 쓰기, 백업, 에이전트 연결은 데스크톱 앱에서만 돼요. 브라우저에서는 그 자리에 안내 문구가 나와요.

## 연결이 안 될 때

| 앱에 나온 말 | 할 일 |
| --- | --- |
| 서버에 Arkism이 없어요 | 위의 서버에서 할 일을 마쳤는지, `arkism connect-info`가 되는지 확인해요. `arkism`이 다른 곳에 있으면 **자세히**의 Arkism 경로에 넣어요. |
| SSH 로그인이 거부됐어요 | 터미널에서 `ssh` 명령이 비밀번호 없이 되는지 확인하거나, 인증 방식을 비밀번호로 바꿔요. |
| 서버에 닿지 못했어요 | 주소·포트와 네트워크를 확인해요. |
| 서버의 Arkism이 오래됐어요 | 서버의 `arkism`을 새로 빌드해 바꿔요. |
