package challenge

import (
	"strings"
	"testing"
	"time"
)

// The Colosseum cycle, checked by hand against Colosseum.cpp: squads, a match against the
// only other player of the class, two battles (one won, one lost on HP), CBP x2 tickets,
// rankings, exchange.
func TestColosseumCycle(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC).Unix())
	a, unitA := insertPlayer(t, d, "A", 30)
	b, unitB := insertPlayer(t, d, "B", 20)

	refused(t, ColosseumBattleStart, a.body(`"KtSHFZY7":[{"3mMAn6L5":"1"}]`),
		"Set up both an Attack and a Defence squad for this class first.")
	refused(t, ColosseumBattleStart, a.body(`"KtSHFZY7":[{"3mMAn6L5":"9"}]`), "This Colosseum class could not be found.")

	deck := func(unit uint32) string {
		u := itoa(unit)
		return `"KtSHFZY7":[{"3mMAn6L5":"1"}],"Pgz43hTE":[` +
			`{"U9ABSYEp":"1","edy7fq3L":"` + u + `","gr48vsdJ":"0","XuJL4pc5":"0"},` +
			`{"U9ABSYEp":"2","edy7fq3L":"` + u + `","gr48vsdJ":"0","XuJL4pc5":"0"},` +
			`{"U9ABSYEp":"1","edy7fq3L":"` + u + `"},{"U9ABSYEp":"1","edy7fq3L":"999"}],` +
			`"vAPeUI3X":[{"U9ABSYEp":"1","peCeLuNq":"102","NungTq5g":"700"},{"U9ABSYEp":"2","peCeLuNq":"999","NungTq5g":"400"}]`
	}
	raw, _ := success(t, ColosseumDeckEdit, a.body(deck(unitA)))
	if !strings.HasPrefix(raw, `{"FfBebG0R":[{"h7eY3sAK":"A","qnccUrMN":"0"`) {
		t.Fatalf("DeckEdit %s", raw)
	}
	row := exec(t, d, "SELECT * FROM user_colosseum_class WHERE user_id = 'A' AND class_id = 1;").At(0)
	if row.String("atk_party") != `[{"P_DISPORDER":"0","P_MEMBER_TYPE":"0","P_USER_UNIT_ID":"`+itoa(unitA)+`"}]` ||
		row.String("def_party") != row.String("atk_party") || row.Int32("atk_formation") != 102 ||
		row.Int32("atk_support") != 700 || row.Int32("def_formation") != 201 || row.Int32("def_support") != 400 {
		t.Fatalf("squads %s / %s", row.String("atk_party"), row.String("def_party"))
	}
	success(t, ColosseumDeckEdit, b.body(deck(unitB)))

	raw, start := success(t, ColosseumBattleStart, a.body(`"KtSHFZY7":[{"3mMAn6L5":"1"}],"fq2C03jh":[{"69vnphig":"2","ciDqCjAF":"bt","59b1eE6N":"bp"}]`))
	enemy := first(t, start, "y7A1mZft")
	if enemy["h7eY3sAK"] != "B" || enemy["1kisc6IF"] != "1" || enemy["2rqxaZ6K"] != "0" || enemy["XRaf10Pu"] != "102" {
		t.Fatalf("adversaire %v", enemy)
	}
	if first(t, start, "fEi17cnx")["lKuj3Ier"] != "8" {
		t.Fatal("two tickets staked")
	}
	restart, _ := success(t, ColosseumBattleRestart, a.body(""))
	if restart != raw {
		t.Fatalf("restart\n%s\n%s", restart, raw)
	}

	// Battle 1 won; battle 2 lost; HP: 150 + 10 against 0 + 200 ("x5" and "-3" count 0):
	// match lost. 2 x (40 + 10) = 100 CBP, no bonus.
	end := `"BZ95Eg3M":[{"1kisc6IF":"1","2QOPHXW1":"1","3pAQY5KW":"1","mFID53JZ":"3","WDYR11jJ":"100,50","chy3HnIm":"0"},` +
		`{"1kisc6IF":"1","2QOPHXW1":"2","3pAQY5KW":"0","mFID53JZ":"9","WDYR11jJ":"10","chy3HnIm":"200,x5,-3"}]`
	raw, _ = success(t, ColosseumBattleEnd, a.body(end))
	want := `{"BZ95Eg3M":[` +
		`{"1kisc6IF":"1","2QOPHXW1":"1","3pAQY5KW":"1","mFID53JZ":"3","43QyxTS5":"0","OUY9jpPA":"100","Sx5H0Ikn":"0","tvWWL9wI":"0","69vnphig":"2","ciDqCjAF":"bt","59b1eE6N":"bp"},` +
		`{"1kisc6IF":"1","2QOPHXW1":"2","3pAQY5KW":"0","mFID53JZ":"5","43QyxTS5":"0","OUY9jpPA":"100","Sx5H0Ikn":"0","tvWWL9wI":"0","69vnphig":"2","ciDqCjAF":"bt","59b1eE6N":"bp"},` +
		`{"1kisc6IF":"1","2QOPHXW1":"3","3pAQY5KW":"0","mFID53JZ":"8","43QyxTS5":"0","OUY9jpPA":"100","Sx5H0Ikn":"0","tvWWL9wI":"0","69vnphig":"2","ciDqCjAF":"bt","59b1eE6N":"bp"}],` +
		`"HgYvs3am":[{"3mMAn6L5":"1","2rqxaZ6K":"1",`
	if !strings.HasPrefix(raw, want) {
		t.Fatalf("BattleEnd\n%s\nexpected at the start\n%s", raw, want)
	}
	if again, _ := success(t, ColosseumBattleEnd, a.body(end)); again != raw {
		t.Fatal("resend: the kept response")
	}
	if cbp := queryInt(t, d, "SELECT cbp FROM user_colosseum WHERE user_id = 'A';"); cbp != 100 {
		t.Fatalf("CBP %d", cbp)
	}
	bRow := exec(t, d, "SELECT * FROM user_colosseum_class WHERE user_id = 'B' AND class_id = 1;").At(0)
	if bRow.Int32("battle_cnt_accept") != 1 || bRow.Int32("win_cnt_accept") != 1 {
		t.Fatal("defender")
	}
	refused(t, ColosseumBattleRestart, a.body(""), "This Colosseum match has already ended.")
	refused(t, ColosseumBattleEnd, a.body(`"BZ95Eg3M":[{"1kisc6IF":"x"},{"1kisc6IF":"42"}]`), "This Colosseum match could not be found.")

	raw, _ = success(t, ColosseumFriendList, a.body(`"KtSHFZY7":[{"3mMAn6L5":"1","ZW19nYrU":"202611"}]`))
	wantA := `{"h7eY3sAK":"A","B5JQyV8j":"name-A","2Fh3J7ng":"30","pn16CNah":"10011","4A6LzBxr":"9","JmFn3g9t":"1",` +
		`"U4pMNjy0":"100","69vnphig":"1","8CEu9Kcm":"0","20iEWRCV":"0","0rAkzg7L":"0","NH65Wj0f":"1","2pAyFjmZ":"0","2rqxaZ6K":"1"}`
	if !strings.HasPrefix(raw, `{"BYaF62TE":[`+wantA+`,`+strings.Replace(wantA, `"NH65Wj0f":"1"`, `"NH65Wj0f":"0"`, 1)+`],"Q5jXpri7":[`) {
		t.Fatalf("ranking\n%s", raw)
	}
	raw, _ = success(t, ColosseumFriendList, a.body(`"KtSHFZY7":[{"3mMAn6L5":"1","ZW19nYrU":"0"}]`))
	if strings.Count(raw, `"h7eY3sAK":"B"`) != 0 || strings.Count(raw, `"h7eY3sAK":"A"`) != 2 {
		t.Fatalf("overall ranking %s", raw)
	}

	raw, _ = success(t, ColosseumGetRewardInfo, a.body(""))
	if !strings.HasPrefix(raw, `{"xNCYRb5G":[{"VgU78CYj":"1","N1b6SUW4":"101","30Kw4WBa":"3","TdDHf59J":"0","37moriMq":"","wJsB35iH":"100000","rPk8gtY5":"1","H218ntr9":"200"}`) ||
		!strings.Contains(raw, `"U6MWwoW4":[{"mQhKzRxu":"1","bkLH47xi":"Bronze Vault"`) {
		t.Fatalf("exchange %s", raw)
	}
	refused(t, ColosseumRewardReceipt, a.body(`"zcN7zXLn":[{"N1b6SUW4":"101"}]`), "You don't have enough CBP for that.")
	exec(t, d, "UPDATE user_colosseum SET cbp = 1000 WHERE user_id = 'A';")
	raw, _ = success(t, ColosseumRewardReceipt, a.body(`"zcN7zXLn":[{"N1b6SUW4":"101"},{"N1b6SUW4":"102"},{"N1b6SUW4":"101"},{"N1b6SUW4":"201"}]`))
	if !strings.Contains(raw, `"N1b6SUW4":"101","30Kw4WBa":"3","TdDHf59J":"0","37moriMq":"","wJsB35iH":"100000","rPk8gtY5":"2"`) ||
		!strings.Contains(raw, `"qnccUrMN":"600"`) {
		t.Fatalf("receipt %s", raw)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'A' AND description LIKE 'Colosseum exchange:%';"); n != 2 {
		t.Fatalf("gifts %d", n)
	}
	refused(t, ColosseumRewardReceipt, a.body(`"zcN7zXLn":[{"N1b6SUW4":"101"}]`), "That reward is no longer available.")
}

// Intended deviation (E8): a saved squad fights only with its places 0 to 4, one unit per
// place. The C++ kept any place < 5 (negatives and duplicates included) and sent the whole
// defense to opponents.
func TestFieldedSquadPlaces(t *testing.T) {
	var party []jsonObject
	for i := 0; i < 60; i++ {
		party = append(party, jsonObject{"P_USER_UNIT_ID": itoa(1000 + i), "P_MEMBER_TYPE": "1", "P_DISPORDER": "0"})
	}
	party = append(party,
		jsonObject{"P_USER_UNIT_ID": "1", "P_MEMBER_TYPE": "1", "P_DISPORDER": "-3"},
		jsonObject{"P_USER_UNIT_ID": "2", "P_MEMBER_TYPE": "1", "P_DISPORDER": "4"},
		jsonObject{"P_USER_UNIT_ID": "3", "P_MEMBER_TYPE": "1", "P_DISPORDER": "5"},
		jsonObject{"P_USER_UNIT_ID": "4", "P_MEMBER_TYPE": "0", "P_DISPORDER": "2"},
		jsonObject{"P_USER_UNIT_ID": "5", "P_MEMBER_TYPE": "1", "P_DISPORDER": "2"},
		jsonObject{"P_USER_UNIT_ID": "6", "P_DISPORDER": "1"}) // without P_MEMBER_TYPE
	squad := fieldedSquad(party)
	var got []string
	for _, m := range squad {
		got = append(got, m["P_DISPORDER"]+":"+m["P_USER_UNIT_ID"])
	}
	if want := "0:1000 1:6 2:4 4:2"; strings.Join(got, " ") != want {
		t.Fatalf("squad %q, expected %q", strings.Join(got, " "), want)
	}
	if squad[2]["P_MEMBER_TYPE"] != "0" {
		t.Fatalf("leader: %v", squad[2])
	}
}

// Intended deviation (E9): two simultaneous ColosseumRewardReceipt pay a unique reward only
// once. The C++ read the rewards taken outside the transaction: both requests passed the
// check and each one paid.
func TestColosseumRewardReceiptRace(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC).Unix())
	a, _ := insertPlayer(t, d, "A", 30)
	success(t, ColosseumGetRewardInfo, a.body(""))
	body := a.body(`"zcN7zXLn":[{"N1b6SUW4":"101"}]`)

	for trial := 0; trial < 10; trial++ {
		exec(t, d, "DELETE FROM user_colosseum_reward WHERE user_id = 'A';")
		exec(t, d, "DELETE FROM user_presents WHERE user_id = 'A';")
		exec(t, d, "UPDATE user_colosseum SET cbp = 100000 WHERE user_id = 'A';")

		// The single connection held: both requests wait, then interleave SQL query by
		// SQL query, like two simultaneous clients.
		hold, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		results := make(chan string, 2)
		for i := 0; i < 2; i++ {
			go func() {
				res, err := call(t, ColosseumRewardReceipt, body)
				switch {
				case err != nil:
					results <- "exception: " + err.Error()
				case res.IsError():
					results <- "rejected: " + res.ErrorMsg
				default:
					results <- "paid"
				}
			}()
		}
		time.Sleep(50 * time.Millisecond)
		_ = hold.Rollback()
		outcomes := []string{<-results, <-results}

		paid := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'A';")
		cbp := queryInt(t, d, "SELECT cbp FROM user_colosseum WHERE user_id = 'A';")
		if paid != 1 || cbp != 100000-200 {
			t.Fatalf("trial %d: %d gift(s), %d CBP remaining; outcomes %v", trial, paid, cbp, outcomes)
		}
		for _, o := range outcomes {
			if o != "paid" && o != "rejected: That reward is no longer available." {
				t.Fatalf("trial %d: outcome %q", trial, o)
			}
		}
	}
}
