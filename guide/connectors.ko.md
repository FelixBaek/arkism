# 연결(커넥터)

[English](connectors.md)

커넥터는 바깥 서비스의 내용을 공간과 맞춰 둡니다. 지난번 이후 바뀐 것만 읽고,
항목마다 파일을 올릴 때와 같은 길을 거칩니다. 개인정보 필터, 공간의 방어 규칙,
비밀 검사가 항목마다 돌고, 항목은 `connector:<provider>:<item>` 이름의 추출
문서가 되며, 후보는 다른 후보처럼 검토를 기다립니다. 상대 서비스에서 지운
항목은 문서를 지우고 근거 출처를 보통의 출처 삭제로 지웁니다. 그 출처에서
나온 것도 함께 지워집니다.

모든 커넥터는 두 사람이 켜기 전까지 꺼져 있습니다.

1. **운영자**가 서비스의 OAuth 앱을 만들고(아래 단계), 서버 설정을 넣습니다.
2. **공간 주인**이 연결하고, 읽을 범위를 고르고, 일정을 켭니다. 앱에서는
   **설정 → 연결 → 서비스 연결**에 있습니다. 서비스마다 **동기화 설정**에서 정하고,
   연결을 끊을 때(또는 나중에) 가져온 문서도 지울 수 있습니다.

여기서 Arkism은 OAuth *클라이언트*입니다. Arkism이 제공자가 되는 MCP 인가
서버와는 별개입니다.

## 서버 설정

| 이름 | 뜻 |
|---|---|
| `ARKISM_CONNECTOR_REDIRECT_URL` | 모든 앱에 등록하는 콜백 주소. 한 컴퓨터에서는 `http://localhost:8091/v1/connectors/oauth/callback`, 서버에서는 `https://arkism.example.com/v1/connectors/oauth/callback` 처럼 씁니다. 앱에 등록한 주소와 글자까지 같아야 합니다 |
| `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET` | Google OAuth 클라이언트 (Google Drive와 Gmail이 함께 씀) |
| `ARKISM_NOTION_CLIENT_ID`, `ARKISM_NOTION_CLIENT_SECRET` | Notion OAuth 클라이언트 |
| `MEMORY_CONNECTOR_SYNC` | `on`이면 워커가 일정이 켜진 커넥터를 돌립니다. 때가 된 커넥터가 있는지 5분마다 봅니다. 기본은 꺼짐이고, 그때는 주인이 **지금 동기화**를 누를 때만 돕니다 |
| `MEMORY_CONNECTOR_KEY` | 선택: 연결 권한을 봉인할 키를 따로 둘 때 넣는 32바이트 hex 키(`openssl rand -hex 32`). 없으면 데스크톱 앱과 Docker 이미지가 이미 넣어 두는 `MEMORY_SESSION_ARCHIVE_KEY`에서 만든 키(HKDF-SHA256, 이름표 `arkism/connector-key/v1`)를 씁니다. 둘 다 없으면 아무것도 연결할 수 없습니다. 나중에 넣으면 그때부터 이 키로 봉인하고, 그전 것은 만든 키로 계속 엽니다. API와 워커에 같은 값을 넣으세요 |

클라이언트가 없는 서비스는 "사용할 수 없음"으로 보이고 연결할 수 없습니다.

## 무엇을 어디에 저장하나

- 공간과 서비스마다 기록 하나(`connectors` 모음): 설정, 상태, 봉인한 권한,
  서비스의 변경 커서, 이미 가져온 항목 목록, 아직 읽지 않은 항목의 제목과 링크.
- 권한(접근·갱신 토큰)은 연결 키(위의 설정)로 AES-256-GCM 봉인하고, 공간과
  서비스에 묶습니다. API로 보이지 않고, 로그에 남지 않고, 내보내지 않습니다.
  봉인한 키가 없어지면 다음 실행 때 주인에게 다시 연결해 달라고 합니다.
- OAuth state와 PKCE 검증값은 서버 메모리에만 10분 동안 있고 한 번만 씁니다.
- 가져온 글은 근거 출처로 저장하고(공간의 `store_document_text`가 꺼져 있으면
  저장하지 않음), 후보는 검토로 갑니다. 후보는 프로젝트의 모두가 함께 쓰는
  기억이고, 앱의 검토 목록에도 그렇게 표시됩니다. 한 사람을 위해 일하는
  에이전트는 저장한 뒤에도 이 기억을 찾지 않습니다
  ([user scopes](principal-tokens.md#user-scopes)).
- 공간을 지우면 커넥터 기록도 함께 지워집니다.

## 한 번의 실행

1. 접근 토큰이 만료되면 갱신합니다(갱신 토큰을 바꿔 주는 서비스는 새 토큰으로 교체).
2. 저장한 커서부터 바뀐 것의 목록을 한 쪽씩 받습니다. 목록에 오른 항목은 커넥터
   기록에서 차례를 기다립니다(`waiting`이 그 수입니다).
3. 하나씩 읽고 저장합니다. 제목·링크·본문이 같은 항목은 비용이 없습니다.
   커넥터 하나는 최대 2000개 항목을 기억합니다.
   혼자 실패한 항목은 다른 항목을 막지 않습니다. 15분 뒤에 다시 읽고, 또 실패하면
   간격을 하루까지 늘려 가며 다시 읽습니다. 주인이 **지금 동기화**를 누르면 바로 다시
   읽습니다. 새 항목이 연달아 세 번 실패하면 그 오류로 실행을 끝냅니다.
4. 지워진 항목의 문서를 지웁니다. 워커가 돌린 실행은 지울 수 없어서, 그런 항목은
   주인이 다음에 돌릴 때까지 `pending_deletes`로 기다립니다.
   지울 때는 그 문서의 이전 판까지 모든 글과, 거기서 나온 것(승인한 기억도)을 함께
   지웁니다. 같은 글을 가진 다른 문서(두 번 온 메일, 복사한 페이지)가 있으면 그 글과
   기억은 남습니다.
   나중에 돌아온 항목(휴지통에서 되살렸거나, `remove_documents`로 끊은 뒤 다시 연결)은
   다시 가져옵니다. 사람이 Arkism에서 지운 글은 다시 가져오지 않고, 이유
   `source_deleted`로 건너뜁니다.

실행은 몇 초마다 어디까지 했는지 저장하고, 다음 실행은 거기서 이어 갑니다. 한도나
오류로 멈추거나 서버가 다시 시작해도 처음부터 하지 않습니다.

- **지금 동기화**는 최대 한 시간까지 일합니다. 답은 늦어도 10초쯤 뒤에 옵니다. 그때까지
  끝나지 않았으면 `running: true`로 답하고 실행은 혼자 이어 가며, 어디까지 했는지는
  커넥터에 보입니다.
- **일정으로 도는 실행**은 워커의 다른 일(임베딩, 추출, 웹훅) 사이에 5초쯤씩 차례를
  받아 남은 것이 없을 때까지 이어 갑니다.
- 커넥터 하나에는 한 번에 한 실행만 일합니다. 서버나 워커가 실행 중에 멈추면 늦어도
  3분 뒤에 다음 실행을 시작할 수 있습니다.

서비스의 호출 한도를 지킵니다. `429`(또는 Google의 한도 `403`)가 오면 실행을 멈추고
`Retry-After` 뒤로 다음 실행을 잡습니다. 권한이 거절되면 상태가 `needs_reauth`가 되고
주인이 다시 연결합니다.

글을 읽을 때는 서버의 한도도 지킵니다. 하루에 만들 수 있는 AI 후보
(`MEMORY_CANDIDATE_DAILY_LIMIT`)나 모델 호출(`MEMORY_MODEL_DAILY_LIMIT`, 정하지 않으면
공간마다 하루 40번)을 다 썼거나, 공간의 추출이 꺼져 있거나 모델이 없으면 잃는 것 없이
실행을 멈춥니다. 이유는 `last_error`에 나오고 나머지는 `waiting`에 남습니다. 일정이 켜진
커넥터는 스스로 이어 갑니다(하루 한도라면 00:00 UTC에).

**미리 보기(dry run).** `POST /v1/connectors/{provider}/sync`에 `dry_run: true`를 주면
10초쯤 같은 일을 하며 무엇을 가져오고·고치고·지울지(제목, 링크, 크기)만 보여 줍니다.
더 남았으면 `more`가 알려 줍니다. 읽은 것은 저장하지 않고 커서도 그대로입니다. 서비스
호출은 하므로, 그 사이에 서비스가 새로 내준 권한만 저장합니다.

## API

콜백을 빼면 모두 주인만 씁니다: `write:connectors` 권한이 있는 사람이고, 범위에
사용자가 있으면 그 사용자 본인.

| 경로 | 하는 일 |
|---|---|
| `GET /v1/connectors` | 모든 서비스의 상태, 일정, 범위, 마지막 결과. `running`과 `waiting`은 지금 도는 실행과 남은 항목 수, `skipped`는 건너뛰었거나 다시 읽으려고 기다리는 항목 중 처음 20개의 이름과 이유 |
| `GET /v1/connectors/{provider}` | 서비스 하나 |
| `PATCH /v1/connectors/{provider}` | 일정(`enabled`, 마지막 실행부터 세는 `interval_minutes` 15–10080)과 범위(`config`) |
| `POST /v1/connectors/{provider}/authorize` | 주인의 브라우저가 열 승인 주소 |
| `GET /v1/connectors/oauth/callback` | 공개. 서비스가 돌려보내는 주소, 권한을 봉인 |
| `POST /v1/connectors/{provider}/sync` | 지금 실행(`running`이면 답한 뒤에도 이어 감), 또는 `dry_run` 미리 보기(실행 중이면 `409 connector_running`) |
| `POST /v1/connectors/{provider}/disconnect` | 권한 삭제·취소. `remove_documents`면 가져온 문서도 지움. 문서가 많으면 답한 뒤에도 이어서 지우고(`running`), 남은 수는 `pending_deletes`에 나옴. 지우지 못한 문서는 같은 요청을 다시 보내면 지움 |

## Google 앱 (Google Drive와 Gmail)

Google Drive와 Gmail은 Google OAuth 클라이언트 하나를 같이 씁니다. 한 번만 만듭니다.

1. Google Cloud 콘솔에서 프로젝트를 만들거나 고릅니다.
2. **API 및 서비스 → 라이브러리**에서 **Google Drive API**(Gmail 커넥터는 **Gmail API**도)를
   사용 설정합니다. 셸에서는 `gcloud services enable drive.googleapis.com gmail.googleapis.com`.
3. **Google 인증 플랫폼 → 브랜딩**에서 **시작하기**를 누르고 앱 이름과 지원 이메일을 넣고,
   대상(Workspace 조직이면 **내부**, 아니면 **외부**)과 연락처 이메일을 넣은 뒤 동의하고 **만들기**.
4. **대상 → 테스트 사용자**(외부만): 연결할 Google 계정을 추가합니다. 앱이 *테스트* 상태면
   최대 100명만 연결할 수 있고 Google이 7일 뒤 권한을 만료시켜서 주인이 다시 연결해야
   합니다(상태 `needs_reauth`). 앱을 게시하면 이 제한은 없어지지만 아래 범위는 *제한된*
   범위라서 Google 검증과, 서버에 데이터를 두는 경우 보안 평가를 요구합니다.
5. **데이터 액세스 → 범위 추가 또는 삭제**에서 `https://www.googleapis.com/auth/drive.readonly`(Drive),
   `https://www.googleapis.com/auth/gmail.readonly`(Gmail)를 추가합니다.
6. **클라이언트 → 클라이언트 만들기**: 유형 **웹 애플리케이션**, 이름은 아무거나,
   **승인된 리디렉션 URI**에 `ARKISM_CONNECTOR_REDIRECT_URL` 값을 글자 그대로 넣습니다.
   같은 컴퓨터의 서버는 `http://localhost:<port>/…`를 쓸 수 있고, 그 밖에는 `https://`여야 합니다.
7. 클라이언트 ID와 클라이언트 보안 비밀을 **바로** 복사해(보안 비밀은 한 번만 보여 줌)
   `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET`에 넣고 서버를 다시 시작합니다.
   6개월 동안 쓰지 않은 OAuth 클라이언트는 Google이 지웁니다.

Arkism은 갱신 토큰을 받으려고 오프라인 접근(`access_type=offline`, `prompt=consent`)을
요청하고 PKCE를 씁니다.

## Google Drive

연결한 계정이 열 수 있는 Google 문서(일반 텍스트로 내보냄)와 텍스트·Markdown 파일을
읽습니다. 공유 드라이브도 포함합니다. 스프레드시트·프레젠테이션·PDF·이미지는 읽지
않고, 10MB가 넘는 파일은 건너뜁니다.

- **읽는 범위:** 폴더가 없으면 계정이 볼 수 있는 모든 지원 파일, `config.folders`(Drive 폴더
  ID, 폴더 링크의 마지막 부분)가 있으면 그 폴더 바로 안의 파일만(하위 폴더 제외).
- **첫 실행:** 파일 목록을 읽은 뒤 Drive 변경 피드로 바꿉니다. 그다음부터는 변경만 읽어서,
  고친 파일은 갱신하고, 지우거나 휴지통에 넣거나 폴더 밖으로 옮긴 파일은 문서를 지웁니다.
- **속도:** 1초에 최대 10번 호출합니다. `403 userRateLimitExceeded`나 `429`는 위와 같이 기다립니다.
- **API:** Drive API v3 `changes.getStartPageToken`, `changes.list`, `files.list`,
  `files.export`(`text/plain`), `files.get?alt=media`. `about.get`으로 연결한 계정을 표시합니다.

## Notion

Notion 워크스페이스가 통합에 공유한 페이지를 Markdown으로 읽습니다.

**앱 만들기:**

1. Notion 개발자 포털(`https://www.notion.so/profile/integrations`, *설정 → 연결 →
   통합 개발 또는 관리*)을 열고 **Public**(OAuth 연결) 유형의 새 통합을 만듭니다.
2. 필요한 정보를 넣고 **OAuth domain & URIs → Redirect URIs**에
   `ARKISM_CONNECTOR_REDIRECT_URL` 값을 글자 그대로 넣습니다.
3. 설치할 수 있는 곳(모든 워크스페이스 또는 고른 곳, 나중에 바꿀 수 없음)을 고릅니다.
4. **Capabilities**에서 **Read content**만 켭니다. 삽입·수정은 끕니다. Arkism은 Notion에
   쓰지 않습니다. 사용자 정보도 필요 없습니다.
5. **OAuth client ID**와 **OAuth client secret**을 `ARKISM_NOTION_CLIENT_ID`,
   `ARKISM_NOTION_CLIENT_SECRET`에 넣고 서버를 다시 시작합니다.

주인이 연결할 때 Notion이 공유할 페이지를 묻습니다. 그 페이지(와 하위 페이지)만 읽고,
나중에 Notion에서 더 공유하면 다음 실행이 가져옵니다.

**동기화 방식:** Notion에는 변경 피드가 없어서, 실행마다 최근 수정 순으로 페이지를
검색하고 지난번 완료된 검색이 본 가장 최근 수정 시각에서 멈춥니다. Notion은 수정 시각을
분 단위로만 주고 검색에도 조금 늦게 보여 주므로, 그 검색 전 10분 안에 고친 페이지는 한 번
더 읽습니다. 내용이 같으면 다시 저장하지 않습니다. 페이지는
`GET /v1/pages/{id}/markdown`으로 읽고, 거절되면 블록에서 읽습니다(3단계, 최대 2000블록).
휴지통으로 옮겼거나 더 이상 공유되지 않는 페이지는, 검색에 휴지통으로 보이거나 읽을 수
없게 되면 문서를 지웁니다. 수정 없이 공유만 조용히 끊긴 페이지는 수정되거나 커넥터를
`remove_documents`로 끊을 때까지 남습니다.

**속도:** 1초에 약 3번 호출합니다(`Notion-Version: 2026-12-01`). `429`는 `Retry-After`만큼
기다립니다. Notion은 갱신 토큰을 바꿔 주므로 갱신할 때마다 새 토큰으로 교체합니다.
계정 자리에는 워크스페이스 이름이 보입니다.

## Gmail

주인이 정한 조건에 맞는 메일만 읽고, 메일함 전체는 읽지 않습니다. 아래 중 하나 이상을 정합니다.

- `config.query`: Gmail 검색창에 넣는 그대로의 검색어(예: `from:release@example.com subject:[release]`)
- `config.labels`: 라벨 이름(또는 ID). 적은 라벨을 **모두** 단 메일만 읽습니다.

둘 다 없으면 설정을 거절하고 실행해도 아무것도 읽지 않습니다. 없는 라벨이면 실행이
`connector_provider_error`로 멈춥니다.

**설정:** 위의 Google 앱에서 Gmail API를 사용 설정하고 `https://www.googleapis.com/auth/gmail.readonly`
범위를 추가합니다. 이 범위는 *제한된* 범위라서 게시하려면 Google 검증과 보안 평가가 필요합니다.
그래서 보통은 앱을 *테스트* 상태로 두고 자기 계정을 테스트 사용자로 넣습니다(이때 권한은 7일 뒤 만료).

**저장하는 것:** 제목, 보낸 사람과 날짜, 일반 텍스트 본문(없으면 HTML 본문을 텍스트로).
첨부 파일은 읽지 않습니다. 메일마다 업로드와 같은 개인정보 필터와 비밀 검사를 거칩니다.

**동기화 방식:** 첫 실행은 조건에 맞는 메일을 모두 읽습니다. 그다음부터는 지난 실행 뒤에 받은
메일(1분 겹침)을 읽고 메일함 기록을 봐서, 지운 메일이나 정한 라벨이 빠진 메일은 문서를 지웁니다.
Gmail이 그만큼 오래된 기록을 갖고 있지 않으면(`404`) 다시 처음부터 읽습니다. 라벨이 빠진 것이 아니라
*검색어*에만 안 맞게 된 메일은 지워지거나 `remove_documents`로 연결을 끊을 때까지 남습니다.

**API:** Gmail API v1 `users.getProfile`, `users.labels.list`, `users.messages.list`,
`users.messages.get`(`format=full`), `users.history.list`(`messageDeleted`, `labelRemoved`).

## 웹 페이지와 이미지

커넥터가 아니라 한 번씩 가져오는 기능입니다. 일정도 OAuth도 없습니다.

**웹 페이지:** `POST /v1/files/memories/url`에 `scope`와 `url`을 보냅니다(`write:memory_candidates`가
있는 사람과 에이전트). 서버가 직접 페이지를 가져오며 웹훅과 같은 외부 연결 보호를 거칩니다.
공개 주소만, DNS 뒤와 최대 5번의 리디렉션마다 검사, 20초, 파일 크기 한도(`MEMORY_FILE_MAX_BYTES`)까지.
페이지의 `<article>`이나 `<main>` 글(없거나 짧으면 페이지 전체)을 남기고 메뉴·머리글·바닥글·
사이드바·폼·스크립트·스타일은 뺍니다. 일반 텍스트·Markdown·PDF 응답도 읽습니다. 글은 응답이나
페이지에 적힌 문자 인코딩으로 읽습니다(EUC-KR·CP949 포함, 올린 텍스트 파일은 적혀 있지 않아도 됩니다).
알 수 없는 인코딩이면 `415 unsupported_encoding`으로 답하고 아무것도 저장하지 않습니다. 글은 개인정보
필터와 비밀 검사를 거쳐 추출 문서 `url:<url>`이 되고, 근거 소스에는 `source_ref` `url:<링크>`가
남습니다. 페이지를 새로 읽으려면 같은 URL을 다시 가져오면 되고, 바뀐 부분만 다시 추출합니다.
`dry_run`은 저장하지 않고 미리 봅니다. 막힌 주소나 실패한 가져오기는 `502 url_fetch_failed`입니다.
이 컴퓨터의 개발 서버를 가져오려면 `ARKISM_URL_ALLOW_PRIVATE=1`을 둡니다.

**설명을 붙인 이미지:** `POST /v1/files/memories`에 png·jpg/jpeg·webp 파일과 `caption`(직접 쓴 설명,
최대 4000바이트)을 보냅니다. `MEMORY_FILE_VISION=1`이면 설명 뒤에 이미지 모델이 읽은 내용(글자와
시각 설명)이 붙고, 아니면 설명만 저장하며 `skipped`에 `image_not_read`가 남습니다. 둘 다 비밀 검사를
거칩니다. `keep_original`은 운영자가 `MEMORY_FILE_KEEP_ORIGINALS=request`(`=1`이면 항상)를 두었을 때
이미지 자체를 블롭 저장소에 보관하고, 비밀을 가린 경우에는 보관하지 않습니다.
