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
		// The value stands where a place or a way of handling could.
		"팀 비밀번호는 hunter2202로 공유한다",
		"사무실 와이파이 비밀번호는 4821로 관리한다",
		"팀 비밀번호는 푸른하늘로 공유한다",
		"비밀번호는 hunter2202에서 바꿨다",
		"My PIN is always 4821",
		"The wifi password is only sunshine",
		"password is also hunter2202",
		"The password is not hunter2202 but sunshine99",
		"The password is stored as hunter2202",
		"The password is saved as sunshine",
		"The token is hidden sunshine",
		"와이파이 pwd는 hunter2202",
		"wifi pw is hunter2202",
		"Don't forget sunshine is the wifi password",
		"와이파이 비밀번호를 바꿨다. 푸른하늘바다로 했다",
		"I changed the wifi password. The new one is sunshine",
		"비밀번호 재설정 코드는 482913이다",
		"The password manager password is sunshine",
		"내 비밀번호 관리자 비밀번호는 푸른하늘이다",
		"Ask for the password for room 4821",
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
		// About a program, a page, a design or the thing itself, not about a value.
		"나는 토큰을 많이 쓰는 것을 싫어한다", "색은 디자인 토큰으로만 지정한다", "We use design tokens instead of hex colors",
		"비밀번호 관리자는 비트워든을 쓴다", "비밀번호 관리자는 1Password를 쓴다", "My password manager is Bitwarden",
		"The password reset page is broken on mobile", "My secret ingredient is miso", "The secret to good bread is time",
		"시크릿 모드로 테스트한다", "회의에서 암호학 책을 추천받았다", "Login uses passkeys, not passwords", "로그인은 비밀번호 대신 패스키를 쓴다",
		"API 키는 .env 파일에 둔다", "로그인 토큰은 1년 뒤 만료된다", "비밀번호는 90일마다 바꾼다", "Passwords must be at least 12 characters",
		"집 와이파이 비밀번호를 바꿨다. 공유기는 거실에 있다", "API keys are always in the vault", "The password is never logged",
		"pin the Go version in go.mod", "회의는 매주 화요일 10시다", "포트는 8091이다",
	} {
		if GivesCredential(s) {
			t.Errorf("held: %q", s)
		}
	}
}
