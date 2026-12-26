# Arkism

> [!WARNING]
> 아직 테스트 개발중이므로 사용하기에 많은 제약이 따릅니다.

[![English](https://img.shields.io/badge/lang-English-blue)](README.md) [![한국어](https://img.shields.io/badge/lang-%ED%95%9C%EA%B5%AD%EC%96%B4-red)](README.ko.md)

[![Release](https://img.shields.io/github/v/release/FelixBaek/arkism)](https://github.com/FelixBaek/arkism/releases/latest)
[![License: MIT](https://img.shields.io/github/license/FelixBaek/arkism)](https://github.com/FelixBaek/arkism/blob/main/LICENSE)

![Arkism — 여러 AI 도구가 함께 쓰는 기억 저장소](images/arkism.png)

**기억은 이어집니다.** Arkism은 여러 AI 코딩 에이전트가 기억과 스킬을 함께 쓰게 해 주는 오픈 소스 앱입니다.

Claude Code, Codex, Gemini CLI, Antigravity를 오가도 맥락이 이어집니다. Arkism은 대화에서 남길 내용을 모으고, AI 검토자가 이를 가려냅니다. 그리고 지금 하는 일에 맞는 활성 기억을 건넵니다. 사람은 꼭 필요한 곳에서만 나섭니다. 실제 에이전트 시험에서 기억은 작업에 전달됐지만, 정적 지침 문서보다 낫다는 증거는 아직 없습니다([보고서](evaluation/reuse-20261015/REPORT.ko.md)). 기억과 스킬, MCP·플러그인 연결을 한곳에서 관리합니다.

> 아래의 제품 소개와 [앞으로의 로드맵](ROADMAP.ko.md)을 구분해 읽어 주세요.

---

## 1. 내 작업은 바뀌어도, 맥락은 이어지도록


- **함께 쓰는 기억.** 결정, 선호, 해결 방법을 출처와 함께 보관합니다.
- **알아서 쌓이고, 결정권은 나에게.** 새 기억은 AI 검토자가 먼저 봅니다. 안전한 기억은 저절로 활성이 됩니다. 개인정보, 자격 증명, 사람이 쓴 기억을 뒤집는 내용은 내 확인을 기다립니다. 어떤 기억이든 언제든 찾고, 고치고, 지우고, 되돌릴 수 있습니다.
- **함께 쓰는 스킬.** 작업 방법을 한곳에서 버전과 이력으로 관리합니다. MCP로 연결된 에이전트는 이를 불러올 수 있고, 스킬 폴더 설치는 Claude Code·Codex·ZCode만 지원합니다.
- **연결된 도구.** 에이전트마다 MCP 서버와 플러그인 연결을 한곳에서 관리합니다.

기본은 내 PC에서 시작합니다. Arkism 계정이나 Docker 없이 쓸 수 있습니다. 기억 추출과 검토에는 내가 고른 모델과 에이전트 로그인을 씁니다. 모델 공급자의 이용 조건과 비용은 따로 적용됩니다.

---

## 2. 기억이 이어지는 방식

![모으기, AI 검토, 활성 기억, 찾아 건네기, 쓰고 돌아보기, 드리밍. 고위험과 모순은 사람을 기다립니다.](images/memory-flow.svg)

모으기, 가려내기, 찾아 건네기, 돌아보기, 가꾸기 순서로 이어집니다.

### 2.1 모으기

![대화에서 비공개 내용을 걸러낸 뒤 출처가 붙은 기억 후보로 정리](images/capture.png)

연결된 에이전트의 대화에서 결정, 선호, 해결 방법을 후보로 정리합니다. 근거가 된 원문을 연결하고, 지원되는 수집 경로에서 비공개 표시와 제외 폴더를 먼저 걸러냅니다.

웹 페이지를 주소로 가져오거나, 이미지에 설명을 붙여 넣을 수도 있습니다. 이미지 모델을 켜 두면 이미지 속 글자와 짧은 묘사도 더합니다. 서비스 연결로 Google Drive, Notion, Gmail의 문서도 가져옵니다([커넥터](guide/connectors.ko.md)). 모두 같은 비공개 필터와 비밀값 검사를 거쳐, 대화처럼 후보가 됩니다.

### 2.2 가려내기: AI가 먼저, 중요한 것은 사람이

![규칙과 AI 검토자가 후보마다 위험도를 매기고, 안전한 후보는 활성이 되며 위험한 후보는 사람을 기다림](images/review.svg)

AI 검토자가 후보마다 위험도를 매기고, 중복·새 버전·모순을 찾습니다. 기본 모델은 Claude Haiku입니다. 로그인된 Claude Code로 실행하고, 실패하면 Sonnet이 대신 답합니다. 다른 모델이나 OpenAI 호환 주소도 고를 수 있습니다. 모델보다 고정 규칙이 먼저 돕니다. 비공개 내용, 개인정보, 자격 증명, 이번 한 번만의 허락, 사용자가 하지 않은 지시는 늘 고위험입니다. 서버에서는 규칙과 모델 사이에 값싼 판정 엔진을 더할 수도 있습니다([검토 비용 단계](guide/server.md#review-cost-tiers)).

공간이 한동안 조용하면(기본 30분, 늦어도 하루에 한 번) Arkism이 그 판정을 알아서 적용합니다.

- **AI가 정하는 것:** 검토자가 남기거나 고쳐 쓰기로 한 후보는 위험도와 상관없이 활성이 됩니다. 버리기로 한 후보와 중복은 거절하고, 새 버전은 옛 기억을 대신합니다. 에이전트의 짐작은 사람이 쓰거나 말한 기억을 대신하지 못하고 거절됩니다. 에이전트가 짐작만 한 상시 규칙은 규칙이 아니라 참고할 기억으로 저장됩니다.
- **사람을 기다리는 것은 이것뿐:** 글에 그대로 적힌 비밀번호나 키와 비공개로 표시한 글, 내가 이번 한 번만 허락한 일, 앱이나 커넥터가 보낸 규칙, 내가 말했다고 하지만 AI에게 내리는 명령처럼 읽히는 글, 어느 쪽이 나중인지 알 수 없는 내 말 두 가지, 열려 있는 충돌, 내가 되돌린 자동 변경.
- **직접 시키면 바로:** 에이전트에게 "이거 까먹지 말고 기억해", "Arkism에 저장해 줘"라고 하면 검토 없이 저장됩니다. 24시간 안에는 되돌릴 수 있습니다. 비밀번호나 키로 보이는 것, 이번 한 번만의 허락, AI에게 내리는 명령처럼 읽히는 글은 검토를 기다립니다.
- **켜면 바로:** 공간의 `activation`을 `instant`로 바꿀 수 있습니다. 그러면 내가 직접 한 저위험 말은 수집 즉시 활성이 되어 바로 다음 대화에서 쓰입니다. 24시간 안에는 사람이 되돌릴 수 있습니다.

자동 변경은 모두 이유와 함께 **정리 이력**에 남습니다. 사람은 변경 하나나 실행 전체를 되돌릴 수 있습니다. 앱에서 내가 더하거나 고치거나 복구한 기억은 바로 저장됩니다. 서버 모델이 쓴 정리·주제 요약·원인 연결은 여전히 사람의 승인을 기다립니다([방법](guide/model-written-review.md)). 정확한 규칙은 [서버 모드](guide/server.md)의 `MEMORY_DREAM`, `MEMORY_ACTIVATION` 항목에 있습니다.

### 2.3 찾아 건네기

![여러 검색 결과를 합쳐 관련 있는 기억을 정해진 분량 안에서 전달](images/retrieval.png)

지금 작업과 관련된 활성 기억을 찾고, 순위를 합쳐 정해진 분량 안에서 건넵니다. 뜻으로 찾으려면 임베딩 설정이 필요합니다. 설정하지 않아도 키워드 검색은 됩니다. 이름 붙은 대상과 그 관계를 담은 지식 그래프를 여러 단계 따라가며 찾을 수도 있습니다. 비서형 앱은 활성 기억으로 만든 짧은 사용자 프로필(규칙, 선호, 사실, 진행 중인 프로젝트)을 받아 갈 수 있습니다.

### 2.4 쓰임 돌아보기

![기억 전달 기록과 그 뒤의 결과 평가를 서로 다른 근거로 보관](images/outcomes.png)

기억을 건넨 기록과 작업 결과 신호를 구분합니다. 건넸다는 사실만으로 모델이 실제로 사용했거나 좋은 결과의 원인이 됐다고 단정하지 않습니다.

### 2.5 가꾸기 — 드리밍

![쓰기, 조용해짐, 정리, 정리 이력, 되돌리기로 이어지는 순환](images/dreaming.svg)

위에서 말한 정리 실행을 드리밍이라고 부릅니다. 검토 판정을 적용하는 것 말고도 여러 일을 합니다. 충돌을 정리하고(내가 직접 한 말이 이기고, 아니면 더 나중 것이 이깁니다), 기한이 지난 기억을 만료하고, 아무도 쓰지 않는 오래된 기억을 보관함으로 옮깁니다. 서버 모델이 있으면 같은 뜻의 기억을 하나로 합치고, 세 개 이상의 기억에 공통된 통찰을 끌어내고, 지식 그래프에 관계를 더합니다. 세 번 이상의 실행에서 얻은 교훈은 새 스킬 버전으로 만듭니다. 이후 실행에서 도움이 안 되면 그 버전을 거둬들입니다.

아무것도 지우지 않으며, 모든 변경은 되돌릴 수 있습니다. 제안·적용·효과 확인은 따로 기록합니다. 적용됐다고 해서 도움이 됐다는 뜻은 아닙니다. 구체적인 보강 순서와 완료 기준은 [로드맵](ROADMAP.ko.md)에 담았습니다.

---

## 3. 기억에서 작업까지

| 영역 | 할 수 있는 일 |
|---|---|
| **MEMORY** | 뜻·단어·시간("지난주", "10월 말")으로 검색, 기억 수정·병합·삭제·되돌리기, 나를 기다리는 후보 처리와 AI가 쓴 정리·주제 요약·원인 연결 검토, 기억을 근거로 답하는 물어보기, 에이전트가 따르는 규칙, 이름과 관계가 보이는 기억 지도, 파일·웹 페이지·설명 붙인 이미지에서 후보 만들기, Google Drive·Notion·Gmail 동기화, 공간을 묶음으로 옮기기, 세션 조회와 내보내기, 사용량·작업·정리 이력·웹훅 확인. 디버그 화면에서는 검색 경로별 점수, 관계 그래프, 스킬 카나리, 지난 시점의 기억 모습을 봅니다. |
| **FLOW** | 지금은 제공하지 않습니다. 팀 실행(협업·회의·자동화) 코드는 저장소에 남아 있지만 지원 범위가 아닙니다. |
| **TOOLS** | 스킬의 버전과 검사 기록, 새 버전을 일부 실행에만 써 보고(카나리) 정해진 주기로 Arkism이 채택하거나 거두기, Git 저장소로 스킬 관리, 스킬을 쓴 에이전트가 보고한 성공·실패 결과(자기 보고이며 따로 검증하지 않음), 에이전트별 MCP·플러그인 연결, 지식 자료 관리. |

지금 Arkism은 기억, 스킬, MCP, 플러그인에 집중합니다. 팀 실행은 그다음 단계에서 다시 다룹니다.

---

## 4. 시작하기

1. [Releases](https://github.com/FelixBaek/arkism/releases/latest)에서 설치 파일을 받습니다. Windows는 `Arkism-X.Y.Z-setup.exe`, Linux(x86_64)는 0.1.40부터 `Arkism_X.Y.Z_amd64.AppImage` 또는 `Arkism_X.Y.Z_amd64.deb`입니다. AppImage는 `chmod +x` 후 실행하고, deb는 `sudo apt install ./Arkism_X.Y.Z_amd64.deb`로 설치합니다. macOS는 지원하지 않습니다.
2. 앱을 열고 **이 PC에서 쓰기**를 고른 뒤 **시작**을 누릅니다. 서버와 데이터베이스가 내 PC에서 실행됩니다.
3. 앱이 Claude Code·Codex 같은 에이전트 설정에 Arkism을 자동으로 잇습니다. 바꾸기 전 파일은 먼저 백업하고, 홈의 **시작하기**에 그 경로를 보여 줍니다. 열려 있던 에이전트는 다시 시작하세요.
4. 기억 후보를 뽑고 검토하려면 Claude Code, Codex, Gemini CLI, Antigravity 중 하나에 로그인돼 있어야 합니다. 홈의 **시작하기 › 기억 뽑을 모델**이 준비됐는지 알려 줍니다. 개인 Google 계정으로 Gemini 모델을 쓰려면 Antigravity에 로그인하고(`agy login`, Gemini CLI는 이제 개인 계정을 받지 않습니다) **설정 › 더 보기 › 역할별 모델**에서 모델을 고릅니다. Antigravity는 직접 고르기 전에는 쓰지 않습니다.
5. 평소처럼 일하면 됩니다. 기억은 저절로 활성이 됩니다. 가끔 홈의 **기억 검토**나 **MEMORY**에서 나를 기다리는 후보를 처리하고, 틀린 기억은 고치거나 지우세요.

처음 쓰는 순서는 [처음 시작하기](https://github.com/FelixBaek/arkism/blob/main/guide/start.ko.md)에 화면 이름 그대로 정리했습니다.

현재 공개 Windows 설치 파일에는 Authenticode 게시자 서명이 없어 SmartScreen 경고가 표시될 수 있습니다. 앱 업데이트 검증 서명은 별개입니다. 설치·업데이트 확인 방법은 [보안 안내](https://github.com/FelixBaek/arkism/blob/main/guide/security-operations.md)를 참고하세요.

여러 PC에서 하나의 Arkism을 쓰려면 앱에서 **서버에 SSH로 연결**을 고릅니다. 서버에 Arkism을 먼저 설치해야 합니다. [서버에 설치하기](https://github.com/FelixBaek/arkism/blob/main/guide/server.ko.md)를 참고하세요. 서버에서는 토큰을 붙여 넣는 대신 OpenID Connect 공급자(Okta, Entra ID, Keycloak, Google Workspace 등)로 로그인하게 할 수 있습니다. [SSO](https://github.com/FelixBaek/arkism/blob/main/guide/sso.md)를 보세요.

앱 없이 Linux 호스트에서 Docker로 서버만 띄우려면(pgvector가 든 Postgres, API, 워커, 원격 MCP, 자동 생성되는 소유자 토큰) [Docker로 서버 실행](https://github.com/FelixBaek/arkism/blob/main/docs/guides/docker.md)을 보세요. 다른 컴퓨터의 에이전트는 [원격 MCP](https://github.com/FelixBaek/arkism/blob/main/docs/guides/remote-mcp.md)로 Arkism 도구를 쓸 수 있습니다. claude.ai, Meta Muse 같은 클라우드 비서는 OAuth로 연결합니다. 승인 화면에서 비서마다 공간 하나와 읽기 전용 또는 읽기·쓰기 권한을 직접 허락합니다. 기본은 꺼져 있고, 공개 HTTPS 주소가 필요합니다([방법](https://github.com/FelixBaek/arkism/blob/main/docs/guides/remote-mcp.md#connecting-cloud-assistants-meta-muse-claudeai-chatgpt)). 서버에 닿지 못해도, 연결된 에이전트는 `arkism sync`가 채운 로컬 캐시로 기억을 찾고 스킬을 불러옵니다. 그동안의 쓰기는 대기열에 두었다가 서버가 다시 답하면 저절로 보냅니다. 암호화된 공간은 캐시하지 않습니다.

공간을 **Google Drive**, **Notion**, **Gmail**과 이어 둘 수 있습니다. Gmail은 내가 정한 검색에 맞는 메일만 읽습니다. 커넥터는 모두 기본으로 꺼져 있고, 읽기만 합니다. 먼저 서버 운영자가 서비스의 OAuth 앱을 만듭니다(Google Cloud 클라이언트 또는 Notion 공개 통합). Arkism의 콜백 주소를 리디렉션 URI로 등록하고, 그 주소와 클라이언트 ID·클라이언트 비밀값을 서버에 넣습니다. 그다음 공간 주인이 **설정 › 연결 › 서비스 연결**에서 연결하고, 읽을 범위를 고르고, 일정을 켭니다. 자세한 단계는 [커넥터 안내](https://github.com/FelixBaek/arkism/blob/main/guide/connectors.ko.md)에 있습니다.

비서형 앱(채팅 앱, 휴대폰 비서, 자동화)은 API 키 하나로 일반 REST API를 써서 장기 기억을 둘 수 있습니다. 찾기, 프로필, 목록, 기억하기, 잊기를 지원합니다. 키는 공간 주인이 **설정 › 연결 › 연결된 앱 · API 키**에서 만듭니다. 키 하나는 공간 하나에, 원하면 그 안의 한 사람에게만 닿습니다. 읽기 전용 또는 읽기·쓰기이고, 90일 안에 만료되며, 만들 때 한 번만 보여 줍니다. 앱이 기억한 내용도 다른 수집처럼 검토를 거칩니다([API 키](https://github.com/FelixBaek/arkism/blob/main/guide/assistant-api-keys.md), 영어). 클라우드에서 도는 앱을 위해 memoryd를 인터넷에 열 때는 반드시 공개 모드(`ARKISM_PUBLIC=on`)를 씁니다. HTTPS와 앱 자격 증명(API 키, OAuth 앱 토큰)만 받고, 소유자용 경로는 이 컴퓨터에서만 열며, 요청 속도를 제한합니다([공개 모드](https://github.com/FelixBaek/arkism/blob/main/guide/public-mode.md), 영어).

내 코드에서 Arkism을 부르려면 Python·TypeScript 클라이언트를 씁니다. 어댑터로 LangChain, LangGraph, LlamaIndex, CrewAI, OpenAI Agents SDK, Vercel AI SDK에 이을 수 있습니다. 클라이언트는 PyPI와 npm에 있습니다.

```bash
pip install arkism-client
npm install arkism-client
```

가장 새 코드를 쓰려면 Python 클라이언트를 이 저장소에서 설치합니다.

```bash
pip install "arkism-client @ git+https://github.com/FelixBaek/arkism.git#subdirectory=sdk/python"
```

TypeScript 클라이언트를 받은 저장소에서 빌드하려면 [sdk/typescript](https://github.com/FelixBaek/arkism/blob/main/sdk/typescript/README.md)를 보세요. 메서드·어댑터·오프라인 테스트는 [개발 가이드](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#client-libraries)에 있습니다.

---

## 5. 내 데이터의 위치와 사용

![내 PC에서 시작하고 수집 제외와 데이터 관리를 직접 결정](images/local-first.png)

**내장 모드의 데이터는 내 PC에 저장됩니다.** 기억, 스킬, 세션 기록과 사용량을 보관하며, 보관되는 세션 원문은 암호화합니다. 서버 모드에서는 설정한 서버의 데이터베이스를 씁니다. 새로 만든 빈 공간은 사람이 기억 본문 암호화를 켤 수 있습니다. 한 서버의 프로젝트를 여러 사람이 함께 써도, 각자의 기억은 본인만 봅니다. 다른 멤버와 그 에이전트는 읽지 못하고, 프로젝트 관리자만 읽을 수 있습니다. 프로젝트 단위 기억은 계속 함께 씁니다. 어떤 사람을 위해 일하는 에이전트는 권한에 그 사람이 들어 있어야 합니다([사용자 범위](https://github.com/FelixBaek/arkism/blob/main/guide/principal-tokens.md#user-scopes), 영어).

기억 후보를 만들고 검토할 때는 관련 대화 일부가 내가 고른 모델 공급자로 전송됩니다. 연결한 외부 도구도 해당 공급자와 통신할 수 있습니다.

- 수집을 멈추거나 제외할 폴더를 설정할 수 있습니다. `.arkism-ignore`로 폴더를 제외할 수도 있습니다.
- `<private>…</private>` 표시가 있는 내용은 지원되는 수집 경로에서 추출·모델 전달 전에 제외합니다. 해당 표시가 포함된 세션은 원문 보관 대상에서도 제외합니다.
- 기억과 세션을 삭제하고, 세션을 내보내고, 데이터를 백업·복원할 수 있습니다. 수집 제외 설정은 이미 저장된 데이터를 지우는 기능과 구분됩니다.

적용 범위와 제한은 [수집·개인정보 안내](https://github.com/FelixBaek/arkism/blob/main/guide/capture-privacy.md), 복구 방법은 [백업 안내](https://github.com/FelixBaek/arkism/blob/main/guide/backup-restore.md)에 있습니다.

---

## 6. 개발과 검증

[![Checks](https://github.com/FelixBaek/arkism/actions/workflows/checks.yml/badge.svg)](https://github.com/FelixBaek/arkism/actions/workflows/checks.yml)
[![CodeQL](https://github.com/FelixBaek/arkism/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/FelixBaek/arkism/security/code-scanning)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/FelixBaek/arkism/badge)](https://scorecard.dev/viewer/?uri=github.com/FelixBaek/arkism)
[![Quality Gate](https://sonarcloud.io/api/project_badges/measure?project=FelixBaek_arkism&metric=alert_status)](https://sonarcloud.io/summary/new_code?id=FelixBaek_arkism)
[![Coverage](https://codecov.io/gh/FelixBaek/arkism/graph/badge.svg)](https://app.codecov.io/gh/FelixBaek/arkism)
[![AI Code Assurance](https://sonarcloud.io/api/project_badges/ai_code_assurance?project=FelixBaek_arkism)](https://sonarcloud.io/summary/new_code?id=FelixBaek_arkism)
[![Dependabot](https://img.shields.io/badge/dependabot-enabled-brightgreen?logo=dependabot)](https://github.com/FelixBaek/arkism/security/dependabot)
[![Secret scanning](https://img.shields.io/badge/secret%20scanning-push%20protection-brightgreen?logo=github)](https://github.com/FelixBaek/arkism/security)

| 자동으로 확인하는 범위 | 검사 내용 |
|---|---|
| **서버와 데이터** | Go 테스트·동시성 검사, PostgreSQL 통합 테스트, OpenAPI 구조와 실제 응답 검증, 오프라인 평가 코드 회귀 검사. |
| **Windows와 데스크톱** | Windows 경로·설치 복구·제거 경계, Rust/Tauri 테스트, Windows Chromium에서 UI와 키보드 조작 회귀 검사, macOS·Linux 빌드 검사. |
| **보안과 코드 품질** | CodeQL, gitleaks, govulncheck, SonarCloud 분석. |
| **테스트 범위** | Codecov로 Go·UI·Windows 설치 관련 코드의 커버리지를 추적하고 변경 코드 기준을 확인. |

일반 CI의 브라우저 회귀 검사와 제품 빌드·화면 비교는 구분됩니다. 제품 빌드·화면 비교는 수동 옵션으로 실행하며, 설치파일 생성과 릴리스 게시도 별도 조건을 따릅니다. 최근 실행 상태는 [GitHub Actions](https://github.com/FelixBaek/arkism/actions)에서 볼 수 있습니다.

제품 개선은 재현 가능한 비교에서 시작합니다. 새로운 방법은 기존 방식과 같은 조건에서 비교하고, 성공뿐 아니라 실패·재시도·확인하지 못한 결과와 전체 비용을 함께 기록합니다. `arkism eval`로 조건별 검색 품질과 비용을 비교합니다([기억 평가](https://github.com/FelixBaek/arkism/blob/main/guide/memory-evaluation.md)). 자동 검사의 통과와 실제 작업에서의 효과는 따로 확인합니다.

개발 환경과 실행 명령은 [개발 안내](https://github.com/FelixBaek/arkism/blob/main/guide/development.md), 기여 방법은 [CONTRIBUTING](https://github.com/FelixBaek/arkism/blob/main/CONTRIBUTING.md), 취약점 신고는 [SECURITY](https://github.com/FelixBaek/arkism/blob/main/SECURITY.md)에 있습니다. `go run ./tools/docsite -out DIR`로 안내 문서를 정적 사이트로 만듭니다. AI 도구용 `llms.txt`도 함께 나옵니다([문서 사이트](https://github.com/FelixBaek/arkism/blob/main/guide/development.md#docs-site)).

---

## 7. 앞으로의 방향

**먼저 비교할 바탕을 만들고, 기억과 복구를 다듬은 뒤, 근거가 있는 확장을 진행합니다.** 기억 품질, 사람이 이해할 수 있는 정정 상태, 스킬·MCP·플러그인 연결, 모델 선택, 도구 호환성을 함께 살핍니다.

[이미지와 설명으로 보는 로드맵 →](ROADMAP.ko.md)

![도구와 대화를 넘어 기억은 이어지고 결정은 사용자가 합니다](images/memory-continues.png)

---

## 라이선스

[MIT](https://github.com/FelixBaek/arkism/blob/main/LICENSE)

### FLOW 호출과 리서치

> 지금은 지원 범위가 아닙니다. 팀 실행 코드는 남아 있지만 기억·스킬·MCP·플러그인에 먼저 집중합니다.

`@리서치`는 기본 조사를, 같은 정의의 `@딥리서치` 별칭은 깊은 조사 진입을 선택합니다. 저장된 리서치에 API로 [개선안을 적용](guide/flow.md)하면 근거 부족 판정과 깊은 별칭이 더해지고 모델·검색 경로·승인·예산은 보존됩니다. 소요 시간만으로 깊은 조사로 전환하지 않습니다. 기존 `$이름` 호출도 유지합니다.

연결된 에이전트는 `run_workflow` 뒤 `wait_workflow`로 같은 실행의 최종 결과를 받습니다. 닫힌 대화 자동 깨움은 지원하지 않으며 재연결 시 같은 ID로 조회합니다. Discord는 원래 대화에 최종 결과를 분할 전달하고 재시작 시 저장된 영수증부터 이어갑니다. 실제 전송 여부가 불명확하면 자동 재발송하지 않습니다. [호출·지원 범위](guide/flow.md)
