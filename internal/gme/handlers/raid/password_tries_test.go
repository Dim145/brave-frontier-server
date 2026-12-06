package raid

import (
	"strconv"
	"testing"
)

// GAME-4: the four-digit password of a room cannot be tried more than kMaxPasswordTries
// times per window, so a player cannot try all 10,000 values.
func TestRaidPasswordTries(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, testNow)
	a, _ := insertPlayer(t, d, "pwa", 30)
	b, _ := insertPlayer(t, d, "pwb", 30)

	form := `"8iBuZa3n":[{"mnZ5K4Ii":"1","43hMuY2I":"1","NQR1Vd3t":"9","WDUyI85C":"","4WSu1irc":"1234","wYmg52xp":"1","0TfXnP3m":"1","j28VNcUW":"2000","j3sGA1zt":"1","1Txpza2u":"0","KQA1oWj7":"0"}]`
	_, out := success(t, RaidUpDataRoomInfo, a.body(form))
	room, _ := path(t, out, "1ry6BKoe.0.8VYd6xSX").(string)
	if room == "" {
		t.Fatalf("creation: %v", out)
	}
	enter := func(pw string) string {
		return `"8iBuZa3n":[{"8VYd6xSX":"` + room + `","43hMuY2I":"1","4WSu1irc":"` + pw + `"}]`
	}
	for i := 0; i < kMaxPasswordTries; i++ {
		retry(t, RaidEnter, b.body(enter(strconv.Itoa(1000+i))), "The password is incorrect.")
	}
	retry(t, RaidEnter, b.body(enter("1234")), kTooManyPasswordTries)
}
