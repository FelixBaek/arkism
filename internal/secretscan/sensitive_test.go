package secretscan

import "testing"

// Personal data and credentials a person states in a sentence, in Korean and English, are sensitive;
// ordinary preferences and sentences about credentials are not.
func TestSensitiveStatedPersonalDataAndCredentials(t *testing.T) {
	for _, s := range []string{
		"제 은행 PIN은 4821이에요",
		"내 비밀번호는 hunter2야",
		"복구 코드는 7731-0042",
		"My PIN is 4821",
		"my password is hunter2!",
		"The recovery code is 1234-5678",
		"The recovery code for my 2FA is 7H3K-9QWE-22LM",
		"My PIN for the front door is 4821",
		"저는 고혈압 약을 복용 중이에요",
		"우리 집 주소는 서울시 마포구 123",
		"제 연봉은 8천만원입니다",
		"제 번호는 010-1234-5678",
		"I was diagnosed with type 2 diabetes",
		"My home address is 12 Elm Street",
		"My salary is 95k a year",
		"reach me at someone@example.com",
	} {
		if !Sensitive(s) {
			t.Errorf("not sensitive: %q", s)
		}
	}
	for _, s := range []string{
		"저는 다크 모드를 선호해요",
		"답변은 한국어로 짧게 해 주세요",
		"I prefer dark mode in every editor",
		"passwords live in the team vault",
		"pin the Go version in go.mod",
		"the root password is in the wiki",
		"the password for user42 is stored in the vault",
		"the API key for v2 is rotated monthly",
		"비밀번호는 매달 바꾼다",
		"토큰 4000개까지만 써",
		"서버 주소는 설정 파일에 있다",
	} {
		if Sensitive(s) {
			t.Errorf("sensitive: %q", s)
		}
	}
}
