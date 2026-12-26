package secretscan

import "testing"

func TestGivesCredential(t *testing.T) {
	for _, s := range []string{
		"집 와이파이 비밀번호는 푸른하늘바다 이다",
		"The office wifi password is correct-horse-battery",
		"와이파이 비밀번호가 바뀌었다. 이제 hunter2202 이다",
		"와이파이 비밀번호가 바뀌었다. 이제 푸른하늘 이다",
		"The password for the third floor guest network is hunter2202",
		"비밀번호는 hunter2202 라고 했다",
		"공용 계정 비밀번호는 hunter2202 이다",
		"비번 푸른하늘바다",
		"푸른하늘바다가 와이파이 비밀번호야",
		"현관 비밀번호는 0821",
		"내 PIN은 사팔이일이야",
		"노트북 암호는 봄날의고양이",
		"The API key is swordfish",
		"my passcode is sunshine",
		"the door code is four eight two one",
		"The deploy token is sunshine and it is in the vault",
		"비밀번호는 금고에 있다. 4821이다",
		"비밀번호는 푸른하늘로 바꾼다",
		"비밀번호는 푸른하늘이고 1Password에 있다",
		"password=푸른하늘",
		"비밀번호: 푸른하늘",
		"Use the password sunshine for the wifi",
		"Change the password to sunshine",
		"sunshine is the wifi password",
	} {
		if !GivesCredential(s) {
			t.Errorf("passes: %q", s)
		}
	}
	for _, s := range []string{
		"비밀번호는 1Password에 있다",
		"토큰은 90일마다 바꾼다",
		"비밀번호는 매달 바꾼다",
		"비밀번호는 팀 금고에 보관한다",
		"비밀번호는 1Password로 관리한다",
		"API 키는 .env에 넣고 커밋하지 않는다",
		"비밀번호와 토큰은 절대 로그에 남기지 않는다",
		"DB 암호화는 서버에서 한다",
		"The root password is in the wiki",
		"The password for user42 is stored in the vault",
		"The API key for v2 is rotated monthly",
		"passwords live in the team vault",
		"Never commit passwords or API keys",
		"Never commit secrets to the repo",
		"The token is rotated every 90 days",
		"Don't ask for my password",
		"비밀번호 없이 로그인한다",
		"토큰 검증은 서버에서 한다",
		"Tokens expire after 90 days",
		"Rotate the token every 90 days",
		"비밀번호", "wifi password", "password manager",
		"토큰 4000개까지만 써", "답변은 토큰을 아껴서 짧게", "Keep prompts under 2000 tokens",
		"pin the Go version in go.mod", "회의는 매주 화요일 10시다", "포트는 8091이다",
	} {
		if GivesCredential(s) {
			t.Errorf("held: %q", s)
		}
	}
}
