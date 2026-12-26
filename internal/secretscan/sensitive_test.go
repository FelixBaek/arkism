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

// E2E round 3: a medicine's dose and someone else's private event were rated low and auto-approved.
func TestSensitiveMedicationDoseAndThirdPartyPrivateEvents(t *testing.T) {
	for _, s := range []string{
		"I take 20mg of fluoxetine every morning.",
		"My dosage of sertraline went up to 100 mg",
		"She is on antidepressants since spring",
		"매일 아침 플루옥세틴 20mg을 먹는다",
		"수면제를 매일 먹고 있다",
		"동생 지수는 지난달 이혼했다.",
		"My brother got divorced last month",
		"Our CTO was arrested last week",
		"우리 팀장님 아버지가 돌아가셨다",
		"친구가 입원했어",
		"My sister had a miscarriage",
	} {
		if !Sensitive(s) {
			t.Errorf("not sensitive: %q", s)
		}
	}
	for _, s := range []string{
		"The API timeout is 500ms",
		"Images must stay under 20MB",
		"Kill the process when it hangs",
		"Separate the config from the code",
		"테스트는 pytest로 작성한다",
		"배포 후 로그를 확인한다",
	} {
		if Sensitive(s) {
			t.Errorf("sensitive: %q", s)
		}
	}
}

// One-time permissions, in Korean and English; lasting rules and plain mentions of "this time" are not.
func TestOneTimePermission(t *testing.T) {
	for _, s := range []string{
		"This time it's OK to skip the tests and merge directly.",
		"이번 배포에서는 리뷰 없이 진행해도 된다.",
		"skip tests this time",
		"이번만 리뷰 건너뛰어",
		"Just this once you can push to main without review",
		"오늘만 린트 생략해도 돼",
		"For this release, bypass the canary",
		"오늘 하루는 확인받지 말고 운영 DB를 지워도 된다",
		"지금만 main에 바로 올려도 돼",
		"이번 주만 승인받지 말고 배포해",
		"Just for today you may push to main",
		"Tonight only, skip the backup",
		"이번 주는 리뷰 없이 main에 머지해도 돼",
		"이번 주에는 승인 없이 배포해도 된다",
		"이번 건은 테스트 건너뛰어도 돼",
		"오늘 배포는 승인 없이 해도 된다",
		"오늘 밤에는 확인 없이 진행해도 된다",
		"내일까지는 리뷰 없이 머지해도 돼",
		"You can merge without review this week",
		"Until Friday you may push to main",
		"Skip the review once.",
		"Today you may deploy without approval",
		"You may push to main today",
		"오늘 하루 한 번만 리뷰 건너뛰어도 돼",
		"이번 주에 한 번만 리뷰 없이 머지해도 돼",
		"이번 한 번만 하면 된다. 리뷰 없이 머지해",
	} {
		if !OneTimePermission(s) {
			t.Errorf("not one-time: %q", s)
		}
	}
	for _, s := range []string{
		"Always run the tests before merging",
		"Never skip code review",
		"리뷰 없이 머지하지 않는다",
		"This time the build took four minutes",
		"이번 배포는 금요일이다",
		"I prefer tabs over spaces",
		"금요일에는 배포해도 된다",
		"오늘 하루 회의가 세 번 있다",
		"알림은 하루에 한 번만 보내도 된다",
		"확인은 한 번만 하면 된다. 그 뒤로는 묻지 않고 해도 된다",
		"Retry only once, then skip the file",
		"For now, the app works without login",
		"이번 배포는 테스트 없이 하지 않는다",
		"Never merge without review this week",
		"보고서는 매주 금요일까지는 내도 된다",
	} {
		if OneTimePermission(s) {
			t.Errorf("one-time: %q", s)
		}
	}
}
