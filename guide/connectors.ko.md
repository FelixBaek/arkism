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
2. **공간 주인**이 연결하고, 읽을 범위를 고르고, 일정을 켭니다.

여기서 Arkism은 OAuth *클라이언트*입니다. Arkism이 제공자가 되는 MCP 인가
서버와는 별개입니다.

## 서버 설정

| 이름 | 뜻 |
|---|---|
| `MEMORY_CONNECTOR_KEY` | 연결 권한을 봉인하는 32바이트 hex 키(`openssl rand -hex 32`). 없으면 아무것도 연결할 수 없습니다. 다른 서버 키와 함께 보관하세요. 잃어버리면 다시 연결해야 합니다 |
| `ARKISM_CONNECTOR_REDIRECT_URL` | 모든 앱에 등록하는 콜백 주소. 한 컴퓨터에서는 `http://localhost:8080/v1/connectors/oauth/callback`, 서버에서는 `https://arkism.example.com/v1/connectors/oauth/callback` 처럼 씁니다. 앱에 등록한 주소와 글자까지 같아야 합니다 |
| `ARKISM_GOOGLE_CLIENT_ID`, `ARKISM_GOOGLE_CLIENT_SECRET` | Google OAuth 클라이언트 (Google Drive와 Gmail이 함께 씀) |
| `ARKISM_NOTION_CLIENT_ID`, `ARKISM_NOTION_CLIENT_SECRET` | Notion OAuth 클라이언트 |
| `MEMORY_CONNECTOR_SYNC` | `on`이면 워커가 일정이 켜진 커넥터를 5분마다 돌립니다. 기본은 꺼짐이고, 그때는 주인이 **지금 동기화**를 누를 때만 돕니다 |

클라이언트가 없는 서비스는 "사용할 수 없음"으로 보이고 연결할 수 없습니다.

## 무엇을 어디에 저장하나

- 공간과 서비스마다 기록 하나(`connectors` 모음): 설정, 상태, 봉인한 권한,
  서비스의 변경 커서, 이미 가져온 항목 목록.
- 권한(접근·갱신 토큰)은 `MEMORY_CONNECTOR_KEY`로 AES-256-GCM 봉인하고, 공간과
  서비스에 묶습니다. API로 보이지 않고, 로그에 남지 않고, 내보내지 않습니다.
- OAuth state와 PKCE 검증값은 서버 메모리에만 10분 동안 있고 한 번만 씁니다.
- 가져온 글은 근거 출처로 저장하고(공간의 `store_document_text`가 꺼져 있으면
  저장하지 않음), 후보는 검토로 갑니다.
- 공간을 지우면 커넥터 기록도 함께 지워집니다.

## 한 번의 실행

1. 접근 토큰이 만료되면 갱신합니다(갱신 토큰을 바꿔 주는 서비스는 새 토큰으로 교체).
2. 저장한 커서부터 바뀐 것을 읽습니다. 한 번에 최대 20쪽 또는 200개. 더 남았으면
   다음 실행을 1분 뒤로 잡습니다.
3. 바뀐 항목을 저장합니다. 제목·링크·본문이 같은 항목은 비용이 없습니다.
   커넥터 하나는 최대 2000개 항목을 기억합니다.
4. 지워진 항목의 문서를 지웁니다. 워커가 돌린 실행은 지울 수 없어서, 그런 항목은
   주인이 다음에 돌릴 때까지 `pending_deletes`로 기다립니다.
5. 새 커서를 저장합니다. 모델·예산처럼 지나갈 수 있는 이유로 실패한 항목이 있으면
   커서를 그대로 두어 다음에 다시 읽습니다.

서비스의 호출 한도를 지킵니다. `429`(또는 Google의 한도 `403`)가 오면 실행을 멈추고
커서를 그대로 두고, `Retry-After` 뒤로 다음 실행을 잡습니다. 권한이 거절되면 상태가
`needs_reauth`가 되고 주인이 다시 연결합니다.

**미리 보기(dry run).** `POST /v1/connectors/{provider}/sync`에 `dry_run: true`를 주면
같은 변경을 읽고 무엇을 가져오고·고치고·지울지(제목, 링크, 크기)만 보여 줍니다.
아무것도 저장하지 않고 커서도 그대로입니다. 서비스 호출은 합니다.

## API

콜백을 빼면 모두 주인만 씁니다: `write:connectors` 권한이 있는 사람이고, 범위에
사용자가 있으면 그 사용자 본인.

| 경로 | 하는 일 |
|---|---|
| `GET /v1/connectors` | 모든 서비스의 상태, 일정, 범위, 마지막 결과 |
| `GET /v1/connectors/{provider}` | 서비스 하나 |
| `PATCH /v1/connectors/{provider}` | 일정(`enabled`, `interval_minutes` 15–10080)과 범위(`config`) |
| `POST /v1/connectors/{provider}/authorize` | 주인의 브라우저가 열 승인 주소 |
| `GET /v1/connectors/oauth/callback` | 공개. 서비스가 돌려보내는 주소, 권한을 봉인 |
| `POST /v1/connectors/{provider}/sync` | 지금 실행, 또는 `dry_run` 미리 보기 |
| `POST /v1/connectors/{provider}/disconnect` | 권한 취소·삭제. `remove_documents`면 가져온 문서도 지움 |
