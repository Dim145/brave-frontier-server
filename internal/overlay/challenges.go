package overlay

// Challenges as seen by the admin forms (batch W13, docs/web/challenges.md): the Frontier Hunter
// rank rewards, server/mst/challenge_rank_reward_mst.json in rows mode, read at startup (the
// table goes out in Initialize). The forge does not know this table's key: the file declares
// it ("key": ["N1b6SUW4"], the reward id, unique in the image). The verdict stays the
// loader's (forge.ValidateMstOverlay, typed read of the cache included): this file only
// reads, composes the change and states its effects.

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// File and columns of the domain.
const (
	PathRankRewardMst = "server/mst/challenge_rank_reward_mst.json"

	ColRankRewardID   = "N1b6SUW4"
	ColRankEvent      = "c5yZnpB4"
	ColRankType       = "9w5e3ZJB"
	ColRankMin        = "u7Ijep5o"
	ColRankMax        = "4BtYr6Eg"
	ColRankRewardType = "30Kw4WBa"
	ColRankTarget     = "TdDHf59J"
	ColRankCount      = "wJsB35iH"
	ColRankParam      = "37moriMq"
	ColRankComment    = "WDUyI85C"

	rankRewardTable = "challenge_rank_reward_mst.json"
)

// declaredKey returns the key a rows-mode file declares ("": none); false if it does not
// read as a list of column names.
func declaredKey(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var key []string
	if err := json.Unmarshal(raw, &key); err != nil {
		return nil, false
	}
	return key, true
}

// keyedRowsFile returns the rows override of table, reread for a table whose key is key; nil
// without a file. A file that declares another key cannot be modified through a form.
func (s *Service) keyedRowsFile(table, key string) (f *mstRowsFile, sum string, err error) {
	p := "server/mst/" + table
	data, present, err := s.readFile(p)
	if err != nil || !present {
		return nil, "", err
	}
	sum = sha(data)
	if f, err = parseRowsFile(p, data); err != nil {
		return nil, sum, err
	}
	if declared, ok := declaredKey(f.Key); !ok || (len(declared) > 0 && !slices.Equal(declared, []string{key})) {
		return nil, sum, &ErrForm{p, tr.M("the file declares another key than %s", key)}
	}
	return f, sum, nil
}

// keyedTable returns a table as the next startup will read it, for a table the forge does
// not know (key declared by the file).
func (s *Service) keyedTable(table, key string) (*MstTable, error) {
	base, err := s.mstBaseRows(table)
	if err != nil {
		return nil, err
	}
	t := &MstTable{Table: table, Key: key, Base: map[string]bool{}, Overlay: map[string]bool{}}
	for _, r := range base {
		t.Base[r.Text(key)] = true
	}
	f, sum, err := s.keyedRowsFile(table, key)
	t.SHA = sum
	if err != nil {
		var form *ErrForm
		if !errors.As(err, &form) {
			return nil, err
		}
		t.Problem, t.Rows = form.Why, base
		return t, nil
	}
	if f == nil {
		t.Rows = base
		return t, nil
	}
	repl := map[string]Row{}
	var added []Row
	for _, raw := range f.Rows {
		r, err := decodeRow(raw)
		if err != nil {
			continue
		}
		k := r.Text(key)
		if _, dup := repl[k]; dup {
			continue
		}
		repl[k] = r
		t.Overlay[k] = true
		if !t.Base[k] {
			added = append(added, r)
		}
	}
	del := map[string]bool{}
	for _, d := range f.Delete {
		k := rawText(d)
		del[k] = true
		t.Deleted = append(t.Deleted, k)
	}
	for _, r := range base {
		k := r.Text(key)
		switch {
		case del[k]:
		case repl[k] != nil:
			t.Rows = append(t.Rows, repl[k])
		default:
			t.Rows = append(t.Rows, r)
		}
	}
	t.Rows = append(t.Rows, added...)
	return t, nil
}

// keyedChange returns the change of server/mst/<table> that applies e, with the key declared
// in the file; the rest of the file is kept. A row that is back to the image's leaves the
// override, and an empty override is deleted.
func (s *Service) keyedChange(table, key string, e MstEdit, baseSHA string) (Change, error) {
	p := "server/mst/" + table
	f, _, err := s.keyedRowsFile(table, key)
	if err != nil {
		return Change{}, err
	}
	if f == nil {
		f = &mstRowsFile{Format: json.RawMessage("1"), Table: table}
	}
	declared, _ := json.Marshal([]string{key})
	f.Key = declared
	base, err := s.mstBaseRows(table)
	if err != nil {
		return Change{}, err
	}
	image := map[string][]byte{}
	for _, r := range base {
		raw, err := marshal(r)
		if err != nil {
			return Change{}, err
		}
		image[r.Text(key)] = raw
	}
	keyOf := func(raw json.RawMessage) string {
		r, err := decodeRow(raw)
		if err != nil {
			return ""
		}
		return r.Text(key)
	}
	drop := func(k string) {
		f.Rows = slices.DeleteFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == k })
	}
	dropDelete := func(k string) {
		f.Delete = slices.DeleteFunc(f.Delete, func(d json.RawMessage) bool { return rawText(d) == k })
	}
	for _, r := range e.Upsert {
		k := r.Text(key)
		if k == "" {
			return Change{}, tr.Errorf("%s: a row without key %s", table, key)
		}
		raw, err := marshal(r)
		if err != nil {
			return Change{}, err
		}
		dropDelete(k)
		switch i := slices.IndexFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == k }); {
		case bytes.Equal(raw, image[k]):
			drop(k)
		case i >= 0:
			f.Rows[i] = raw
		default:
			f.Rows = append(f.Rows, raw)
		}
	}
	for _, k := range e.Remove {
		drop(k)
		if _, inBase := image[k]; inBase && !slices.ContainsFunc(f.Delete, func(d json.RawMessage) bool { return rawText(d) == k }) {
			quoted, _ := json.Marshal(k)
			f.Delete = append(f.Delete, quoted)
		}
	}
	for _, k := range e.Revert {
		drop(k)
		dropDelete(k)
	}
	if len(f.Rows) == 0 && len(f.Delete) == 0 {
		return Change{Path: p, Delete: true, BaseSHA: baseSHA}, nil
	}
	if f.Rows == nil {
		f.Rows = []json.RawMessage{}
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: p, Content: out, BaseSHA: baseSHA}, nil
}

// RankRewardTable returns challenge_rank_reward_mst as the next startup will read it
// (override included if it reads), by reward id.
func (s *Service) RankRewardTable() (*MstTable, error) {
	return s.keyedTable(rankRewardTable, ColRankRewardID)
}

// RankRewardChange returns the change of server/mst/challenge_rank_reward_mst.json that
// applies e (rows replaced or added by their id, removed, returned to the image).
func (s *Service) RankRewardChange(e MstEdit, baseSHA string) (Change, error) {
	return s.keyedChange(rankRewardTable, ColRankRewardID, e, baseSHA)
}

// ---- Effects in the preview -------------------------------------------------------------

func init() { domainEffects = append(domainEffects, challengesDomainEffects) }

func challengesDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path == PathRankRewardMst {
		return capEffects(rankRewardEffects(cur, next))
	}
	return nil
}

func rankRewardLabel(r *packets.ChallengeRankRewardMst) i18n.Msg {
	places := tr.N("unranked")
	switch {
	case r.RankMin > 0 && r.RankMax == 0:
		places = tr.M("places %d and beyond", int(r.RankMin))
	case r.RankMin > 0 && r.RankMin == r.RankMax:
		places = tr.M("place %d", int(r.RankMin))
	case r.RankMin > 0:
		places = tr.M("places %d to %d", int(r.RankMin), int(r.RankMax))
	}
	board := tr.N("total ranking")
	if r.RankType != 1 {
		board = tr.M("board %d", int(r.RankType))
	}
	return tr.M("Rank reward %d (event %d, %s, %s)", int32(r.RewardID), int32(r.FronhunID), board, places)
}

func rankRewardPrize(r *packets.ChallengeRankRewardMst) i18n.Msg {
	if r.RewardType == 10 {
		return tr.M("Hunter rank +%d", int(r.TargetCnt))
	}
	return tr.M("%d × type %d, target %d", int32(r.TargetCnt), int32(r.RewardType), int32(r.TargetID))
}

// rankRewardEffects returns the rank rewards that change at the next startup.
func rankRewardEffects(cur, next *env) []i18n.Msg {
	before, ok1 := mergedRows[packets.ChallengeRankRewardMst](cur, rankRewardTable)
	after, ok2 := mergedRows[packets.ChallengeRankRewardMst](next, rankRewardTable)
	if !ok1 || !ok2 {
		return nil
	}
	old := make(map[int32]*packets.ChallengeRankRewardMst, len(before))
	for i := range before {
		old[int32(before[i].RewardID)] = &before[i]
	}
	var out []i18n.Msg
	seen := map[int32]bool{}
	for i := range after {
		r := &after[i]
		id := int32(r.RewardID)
		seen[id] = true
		o, ok := old[id]
		switch {
		case !ok:
			out = append(out, tr.M("%s added: %s.", rankRewardLabel(r), rankRewardPrize(r)))
		case *o != *r:
			line := tr.M("%s: %s → %s", rankRewardLabel(r), rankRewardPrize(o), rankRewardPrize(r))
			if rankRewardLabel(o).String() != rankRewardLabel(r).String() {
				line = tr.M("%s (before: %s)", line, rankRewardLabel(o))
			}
			if o.Commentm != r.Commentm {
				line = tr.M("%s, line changed", line)
			}
			out = append(out, tr.M("%s.", line))
		}
	}
	for i := range before {
		if r := &before[i]; !seen[int32(r.RewardID)] {
			out = append(out, tr.M("%s removed (%s).", rankRewardLabel(r), rankRewardPrize(r)))
		}
	}
	if len(out) == 0 {
		out = append(out, tr.N("No rank reward changes."))
	}
	return out
}
