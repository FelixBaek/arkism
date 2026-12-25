// Megabyte archives exceed the production search deadline under the race detector; the plain test run covers them.
//go:build !race

package memory

import (
	"strings"
	"testing"
)

func TestUsageSearchPrivateSpanInAnOversizedMessage(t *testing.T) {
	filler, huge := strings.Repeat("다른 말 ", 1000), strings.Repeat("filler text ", archiveRecordLimit/12+1000)
	cases := map[string]privateSpanCase{
		"window inside private": {huge + "<PRIVATE>" + filler + "배포 롤백 암구호", "배포 롤백", ""},
		"in the open":           {huge + filler + "공개 배포 롤백", "배포 롤백", "공개 배포 롤백"},
	}
	testUsageSearchPrivateFurtherOn(t, cases, func(*testing.T) Repository { return nil })
	t.Run("postgres", func(t *testing.T) {
		testUsageSearchPrivateFurtherOn(t, cases, func(t *testing.T) Repository { return isolatedPostgres(t) })
	})
}
