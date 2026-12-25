package boot

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { gme.SetLogger(quiet) }

// useCache installs a fresh cache for the duration of the test.
func useCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// newTestDB returns a fresh, migrated SQLite database.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	if c := cache.Instance(); c != nil {
		c.FillMigrationEnv(env)
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

var u1 = gme.UserIdentity{GumiUserID: "g1", UserID: "u1"}

func insertUser(t *testing.T, d db.Database) {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ('g1');")
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('u1', 'g1', '', 'u1', 1);")
}

func TestParseNewsTime(t *testing.T) {
	base := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC).Unix()
	cases := []struct {
		in   string
		want int64
	}{
		{"2026-10-17 12:00:00", base},
		{"2026-10-17T12:00:00Z", base},
		{"2026-10-17 12:00", base},
		{"2026-10-17", base - 12*3600},
		{" 2026-10-17", base - 12*3600}, // %4d skips whitespace
		{"2026-10-1712:00:00", base},    // the format's whitespace accepts zero whitespace
		{"2026-1-5", time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC).Unix()},
		{"2026-10-17 12:00:00+09:00", -1}, // trailing text rejected
		{"2026-10-17 25:00:00", -1},
		{"1999-12-31", -1},
		{"2026-02-30", -1}, // year_month_day::ok()
		{"2028-02-29", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC).Unix()},
		{"", -1},
		{"abc", -1},
	}
	for _, c := range cases {
		if got := ParseNewsTime(c.in); got != c.want {
			t.Errorf("ParseNewsTime(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// oracleEmptyNews is the URL the oracle sends without news (balance_root "./balance"
// missing), taken from its Initialize (phase 0 corpus).
const oracleEmptyNews = "data:text/html;charset=utf-8,%3C!doctype%20html%3E%3Chtml%20lang=%22en%22%3E%3Chead%3E%3Cmeta%20charset=%22utf-8%22%3E%3Cmeta%20name=%22viewport%22%20content=%22width=device-width,initial-scale=1%22%3E%3Ctitle%3EWhat's%20new%3C/title%3E%3Cstyle%3Ehtml%7Bbackground:%230b1114%7Dbody%7Bmargin:0;padding:14px%2016px%2028px;color:%23e8e2d0;font:15px/1.55%20sans-serif%7Dh2%7Bmargin:0%200%202px;font-size:18px;color:%23f5cf6b%7D.date%7Bmargin:0%200%2010px;font-size:12px;color:%239aa7ab%7Darticle%7Bmargin:0%200%2022px%7D%3C/style%3E%3C/head%3E%3Cbody%3E%3Cp%20class=%22empty%22%3ENo%20news%20right%20now.%3C/p%3E%3C/body%3E%3C/html%3E%3C!--"

func TestNewsNoticeLikeOracle(t *testing.T) {
	c := useCache(t)
	SetDirs("", t.TempDir())
	t.Cleanup(func() { SetDirs("", "") })

	// Overlay disabled: system/notice_info.json stays.
	c.ServerConfig().BalanceRoot = ""
	info := packets.NoticeInfo{ID: 3876, URL: "http://x"}
	ApplyNewsNotice(&info, "en")
	if info.ID != 3876 || info.URL != "http://x" {
		t.Fatalf("overlay disabled: %+v", info)
	}

	// "./balance" missing, like the oracle: empty page, id 0.
	c.ServerConfig().BalanceRoot = "./balance"
	ApplyNewsNotice(&info, "en")
	if info.ID != 0 || info.URL != oracleEmptyNews {
		t.Fatalf("empty page: %+v", info)
	}
}

func TestNewsPosts(t *testing.T) {
	c := useCache(t)
	base := t.TempDir()
	SetDirs("", base)
	t.Cleanup(func() { SetDirs("", "") })
	c.ServerConfig().BalanceRoot = "./balance"
	dir := filepath.Join(base, "balance", "news")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "posts.json")
	write := func(text string, mtime time.Time) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"page":{"title":"News & <co>"},"posts":[
		{"id":1,"title":"Old","body":"a\nb","start":"2026-10-01 00:00:00"},
		{"id":2,"title":"Pinned","html":"<article>P</article>","start":"2026-10-02","priority":5,
		 "published":"2026-10-10 00:00:00"},
		{"id":3,"title":"Future","start":"2026-12-01"},
		{"id":4,"title":"Ended","start":"2026-09-01","end":"2026-10-05"},
		{"id":0,"title":"No id","start":"2026-10-01"},
		{"id":5,"title":"","start":"2026-10-01"},
		{"id":6,"title":"Bad","start":"2026-10-01","end":"soon"},
		{"id":7,"title":"Extra","start":"2026-10-03","unknown":true}]}`, time.Unix(1000, 0))

	now := uint64(time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC).Unix())
	posts := VisibleNewsPosts(now)
	var ids []int32
	for _, p := range posts {
		ids = append(ids, p.ID)
	}
	if want := []int32{2, 7, 1}; !equal(ids, want) {
		t.Fatalf("visible announcements %v, want %v", ids, want)
	}

	news, ok := GetNewsNotice(now, "en")
	if !ok {
		t.Fatal("announcements disabled")
	}
	// Appeared the latest: publication of no. 2 (2026-10-10).
	appeared := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC).Unix()
	if want := KNewsIDBase + int32((appeared-KNewsEpoch)/60); news.ID != want {
		t.Fatalf("id %d, want %d", news.ID, want)
	}
	html, err := url.PathUnescape(strings.TrimPrefix(news.URL, "data:text/html;charset=utf-8,"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<title>News &amp; &lt;co&gt;</title>",
		"<article>P</article>",
		`<article><h2>Old</h2><p class="date">2026-10-01</p><p>a<br>b</p></article>`,
		"</body></html><!--",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page without %q:\n%s", want, html)
		}
	}
	if strings.Index(html, "<article>P</article>") > strings.Index(html, "<h2>Old</h2>") {
		t.Error("order: priority first")
	}

	// An unreadable file keeps the previous copy.
	write(`{"posts":[`, time.Unix(2000, 0))
	if got := len(VisibleNewsPosts(now)); got != 3 {
		t.Fatalf("after an unreadable file: %d announcements", got)
	}
	// File removed: empty array.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if news, ok := GetNewsNotice(now, "en"); !ok || news.ID != 0 {
		t.Fatalf("file removed: %+v %v", news, ok)
	}
}

func equal[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMstVersions(t *testing.T) {
	c := useCache(t)
	base := t.TempDir()
	docRoot := filepath.Join(base, "game_content")
	SetDirs(docRoot, base)
	t.Cleanup(func() { SetDirs("", "") })
	c.ServerConfig().BalanceRoot = "./balance"

	table := func(root, folder, manifest string, parts ...string) {
		dir := filepath.Join(root, folder)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, p := range parts {
			if err := os.WriteFile(filepath.Join(dir, p), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	content := filepath.Join(docRoot, "content")
	table(content, "F_AREA_MST", `{"table":"F_AREA_MST","file_key":"vj6fEsg7","version":700,"file_count":1,"record_num":411,"extra":1}`,
		"Ver700_vj6fEsg7.dat")
	table(content, "F_UNIT_MST", `{"table":"F_UNIT_MST","file_key":"k","version":5,"file_count":2,"record_num":9}`,
		"Ver5_k_1.dat") // part 2 missing: skipped
	table(content, "F_WRONG", `{"table":"F_OTHER","file_key":"k","version":1,"file_count":1}`, "Ver1_k.dat")
	table(content, "F_BAD", `{"table":1}`)
	table(content, "F_ZERO", `{"table":"F_ZERO","file_key":"k","version":0,"file_count":1}`)
	balance := filepath.Join(base, "balance", "content")
	table(balance, "F_AREA_MST", `{"table":"F_AREA_MST","file_key":"vj6fEsg7","version":701,"file_count":1,"record_num":412}`,
		"Ver701_vj6fEsg7.dat")
	table(balance, "F_ITEM_MST", `{"table":"F_ITEM_MST","file_key":"i","version":3,"file_count":1,"record_num":2}`,
		"Ver3_i.dat")

	rows := MstVersions()
	if len(rows) != 2 || rows[0].ID != "F_AREA_MST" || rows[0].Version != 701 || rows[0].RecordNum != 412 ||
		rows[1].ID != "F_ITEM_MST" || rows[1].FileCount != 1 {
		t.Fatalf("tables: %+v", rows)
	}

	// Without a content directory or an overlay: nothing.
	SetDirs(filepath.Join(base, "absent"), filepath.Join(base, "absent"))
	c.ServerConfig().BalanceRoot = ""
	if rows := MstVersions(); len(rows) != 0 {
		t.Fatalf("without content: %+v", rows)
	}
}

func TestFeatureGates(t *testing.T) {
	c := useCache(t)
	c.InitializeResp().Defines.MaxTeamLv = 999
	// BF_LOCK_FIXES=false: the C++ row, alone (the Colosseum, intended deviation E28:
	// feature_gates_test.go).
	gme.SetLockFixes(false)
	t.Cleanup(func() { gme.SetLockFixes(true) })
	gates := FeatureGates(nil)
	if len(gates) != 1 || gates[0].FeatureID != 15 || gates[0].ReqID != 1 || gates[0].ReqValue != 1000 ||
		gates[0].FeatureName != "Challenge Arena (second arena id; setNewForArena marks both)" {
		t.Fatalf("padlocks: %+v", gates)
	}
	if got := string(packets.Marshal(&gates[0])); got != `{"e63D1BV0":"15","De5dk137":"Challenge Arena (second arena id; setNewForArena marks both)","3NHiD5Ei":"1","37DXiFyl":"1000"}` {
		t.Fatalf("JSON: %s", got)
	}
	c.InitializeResp().Defines.MaxTeamLv = 0
	if got := UnreachableLevel(); got != 100000 {
		t.Fatalf("without definition: %d", got)
	}
}

func TestFeatureVisitsAndTrophies(t *testing.T) {
	c := useCache(t)
	d := newTestDB(t)
	insertUser(t, d)

	if visits, err := LoadFeatureVisits(ctx, d, u1); err != nil || len(visits) != 0 {
		t.Fatalf("no visit: %+v %v", visits, err)
	}
	exec(t, d, "INSERT INTO user_entered_features(user_id,feature_id,dungeon_id) VALUES ('u1',7,0),('u1',2,30),('u1',2,10);")
	visits, err := LoadFeatureVisits(ctx, d, u1)
	if err != nil || len(visits) != 3 || visits[0].FeatureID != 2 || visits[0].DungeonID != 10 ||
		visits[2].FeatureID != 7 || visits[2].NewFlg != 0 {
		t.Fatalf("visits: %+v %v", visits, err)
	}

	c.InitializeResp().TrophyGrade = []packets.TrophyGradeMst{
		{ID: 1, TrophyID: 100010, Grade: 1, ClearCond: 1},
		{ID: 2, TrophyID: 100010, Grade: 2, ClearCond: 5},
		{ID: 3, TrophyID: 100110, Grade: 1, ClearCond: 2},
		{ID: 4, TrophyID: 100180, Grade: 1, ClearCond: 1},
		{ID: 5, TrophyID: 300010, Grade: 1, ClearCond: 0}, // no counter: never reached
		{ID: 6, TrophyID: 100030, Grade: 1, ClearCond: 1000},
	}
	exec(t, d, "INSERT INTO user_unit_dictionary (user_id, unit_id) VALUES ('u1', 10011), ('u1', 10030);")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u1', 20000, 3);")
	archive := packets.UserTeamArchive{LoginCnt: 3, ZelGet: 999}
	grades, err := LoadTrophyGrades(ctx, d, u1, &archive)
	if err != nil {
		t.Fatal(err)
	}
	var got []int32
	for _, g := range grades {
		if g.UserID != "u1" {
			t.Fatalf("user_id: %+v", g)
		}
		got = append(got, int32(g.GradeID))
	}
	if !equal(got, []int32{1, 3, 4}) {
		t.Fatalf("tiers %v", got)
	}
}
