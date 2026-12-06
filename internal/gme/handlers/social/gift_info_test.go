package social

import (
	"strings"
	"testing"
)

func TestGiftHandlers(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "GA", 10, "7")
	b := insertPlayer(t, d, "GB", 10, "8")
	insertPlayer(t, d, "GC", 10, "9")
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, favorite, created_at) VALUES"+
		" ('GA', 'GB', 1, 0, 1), ('GB', 'GA', 1, 0, 1);")

	// Opening the screen: the daily gift of the simulated friend.
	inbox := list(decode(t, success(t, GetGiftInfo, a.body(""))), "30uygM9m")
	if len(inbox) != 1 || inbox[0]["yDiG31Fe"] != "n9ZMPC0t" || inbox[0]["B5JQyV8j"] != "DecompFriend" || inbox[0]["fa6WwE9u"] != "0" {
		t.Fatalf("inbox = %v", inbox)
	}
	gift := inbox[0]["gNE76SLp"].(string)
	zel := int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'GA';")

	// Wish, claim (repeated id, unreadable piece), sends (friend, not a friend, oneself,
	// malformed pair); the response is the box reloaded after the commit.
	body := a.body(`"Gg5c3eM6":[{"s2WnRw9N":"200","23Xi0jom":"` + gift + `,` + gift + `,x","qD74LPXb":"GB:100,GB:300,GC:100,GA:100,bad"}]`)
	got := list(decode(t, success(t, FixGiftInfo, body)), "30uygM9m")
	if len(got) != 1 || got[0]["1px2dbX3"] != "GB" || got[0]["eDj82kMN"] != "100" || got[0]["fa6WwE9u"] != "1" || got[0]["B5JQyV8j"] != "name-GA" {
		t.Errorf("after FixGiftInfo = %v", got)
	}
	if exec(t, d, "SELECT want_gift FROM user_info WHERE id = 'GA';").At(0).String("want_gift") != "200" ||
		exec(t, d, "SELECT received FROM user_gifts WHERE id = $1;", gift).At(0).Int32("received") != 1 ||
		int64Of(t, d, "SELECT COUNT(*) AS v FROM user_gifts WHERE from_user_id = 'GA';") != 1 {
		t.Error("preference, claim, a single send")
	}
	if int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'GA';") == zel &&
		int64Of(t, d, "SELECT friend_points AS v FROM user_info WHERE id = 'GA';") == 0 &&
		int64Of(t, d, "SELECT COUNT(*) AS v FROM user_items WHERE user_id = 'GA';") == 0 &&
		int64Of(t, d, "SELECT karma AS v FROM user_info WHERE id = 'GA';") == 0 {
		t.Error("the claimed gift is paid out")
	}
	// The same body sent again: nothing twice; an empty wish replaces nothing.
	success(t, FixGiftInfo, a.body(`"Gg5c3eM6":[{"s2WnRw9N":"","23Xi0jom":"`+gift+`","qD74LPXb":"GB:100"}]`))
	if int64Of(t, d, "SELECT COUNT(*) AS v FROM user_gifts WHERE from_user_id = 'GA';") != 1 ||
		exec(t, d, "SELECT want_gift FROM user_info WHERE id = 'GA';").At(0).String("want_gift") != "200" {
		t.Error("idempotent")
	}
	// B sees A's gift, then its own of the day (created on opening), by id.
	inbox = list(decode(t, success(t, GetGiftInfo, b.body(""))), "30uygM9m")
	if len(inbox) != 2 || inbox[0]["yDiG31Fe"] != "GA" || inbox[0]["B5JQyV8j"] != "name-GA" || inbox[0]["pn16CNah"] != "10011" ||
		inbox[1]["yDiG31Fe"] != "n9ZMPC0t" {
		t.Errorf("B's inbox = %v", inbox)
	}

	// A DrogonDbException during the writes: "{}" as a success.
	exec(t, d, "DROP TABLE user_gifts;")
	if raw := success(t, FixGiftInfo, a.body(`"Gg5c3eM6":[{"s2WnRw9N":"300","23Xi0jom":"1","qD74LPXb":""}]`)); raw != "{}" {
		t.Errorf("database error = %s", raw)
	}
	// The preference written in the same transaction: rolled back.
	if exec(t, d, "SELECT want_gift FROM user_info WHERE id = 'GA';").At(0).String("want_gift") != "200" {
		t.Error("transaction rolled back")
	}
	// GetGiftInfo catches nothing: the exception leaves.
	if _, err := call(t, GetGiftInfo, a.body("")); err == nil {
		t.Error("GetGiftInfo without a table")
	}
}

// Intended deviation (E6): the stored gift preference keeps its first three pieces;
// oversized, it is not stored (the previous one stays).
func TestClipWantGift(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "",
		"200":                            "200",
		"200,300":                        "200,300",
		"200,300,400":                    "200,300,400",
		"200,300,400,500":                "200,300,400",
		"1,1," + "1" + ",1,1,1,1":        "1,1,1",
		",,,":                            ",,",
		strings.Repeat("1,", 500000):     "1,1,1",
		strings.Repeat("9", 65):          "",
		"1,2," + strings.Repeat("9", 70): "",
	} {
		if got := clipWantGift("u", in); got != want {
			t.Errorf("clipWantGift(%.40q…) = %.40q, want %q", in, got, want)
		}
	}
}
