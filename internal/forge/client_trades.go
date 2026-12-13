package forge

// Go extension (X37, docs/intended-deviations.md; docs/web/units.md § "Alternate artworks"):
// the Merit Shop offers that the server sells and the client's table does not have.
//
// The finding (emulator, 2026-12-13, a private study § 9; already in
// a private study § 3 bis): the client draws the Merit Shop from its own
// F_ACHIEVEMENT_TRADE_MST (4 parts, 32,500 rows) and shows an offer only if its id is there;
// the copy that GetAchievementInfo sends only says which of them are on sale. An offer that
// server/mst/achievement_trade_mst.json adds under a new id was sold by the server and never
// shown (the 34 alternate artworks of batch AA3).
//
// At the first load of achievement_trade_mst.json, when its override is merged, the offers of
// the server table as startup loads it whose id the client's table lacks are added at the end
// of its last part, and the table is published like X20's: a new version announced by
// Initialize, its parts served under /mst/ (the X9 hooks ClientUnitTables, ClientUnitPart).
// The client's columns are the server's, in the same order (survey of 2026-12-13): the server
// row is published as it is. An offer the client already has is not rewritten. Without an
// override, or when the client knows every offer, nothing is read or published: the previous
// path.

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

const (
	// colTrade is the offer id of achievement_trade_mst.
	colTrade = "Mdgsh04u"
	// kMaxClientTradeOffers caps the offers published at once.
	kMaxClientTradeOffers = 1024
	// ClientTradesTable is the server table whose override gets the Merit Shop published;
	// PathClientTrades, that override (logs, admin).
	ClientTradesTable = "achievement_trade_mst.json"
	PathClientTrades  = "server/mst/" + ClientTradesTable
)

// clientTradeSpec is the Merit Shop table: the server's achievement_trade_mst.json and the
// client's F_ACHIEVEMENT_TRADE_MST (Ver432_qJBsPw38_1..4.dat; AES key found in libgame.so,
// the one of scripts/expired_rows_layer.py), replaceable by BF_CLIENT_MST_KEYS.
var clientTradeSpec = clientTableSpec{"achievement_trade_mst.json", "82CcMZhp", []string{colTrade}, "F_ACHIEVEMENT_TRADE_MST", "qJBsPw38", "zGcIk58e"}

// ClientTradesStatus is what startup did with the Merit Shop offers the client lacks.
type ClientTradesStatus struct {
	// Present: the override was merged and read; Applied: the client's table is published
	// with Offers (their ids), or the client already had every offer (Offers empty).
	Present, Applied bool
	Error            string
	Offers           []string
	Table            ClientTableInfo // when Offers is not empty
}

// ClientTradesVerdict is the dry-run verdict on a server table text (the override's merge).
type ClientTradesVerdict struct {
	Error  string
	Offers []string
	Table  ClientTableInfo
}

var clientTradesState struct {
	sync.Mutex
	loaded bool
	status ClientTradesStatus
	table  *clientTable
}

// clientTradesLoad serializes the startup load.
var clientTradesLoad sync.Mutex

// judgeClientTrades returns the client table published with the offers of text (the server
// table, {"82CcMZhp": [rows]}) whose id the client lacks; nil when it lacks none.
func judgeClientTrades(text []byte, src ClientUnitsSource) (*clientTable, []string, error) {
	rows, _, err := cuServerRows(text, clientTradeSpec)
	if err != nil {
		return nil, nil, err
	}
	ps := ClientPlacesSource{MstRoot: src.MstRoot, AssetRoots: src.AssetRoots, BalanceRoot: src.BalanceRoot, memo: src.memo}
	for _, root := range append([]string{src.BalanceRoot}, src.AssetRoots...) {
		if root != "" && isRegularFile(filepath.Join(root, "content", clientTradeSpec.ID, "manifest.json")) {
			return nil, nil, refuse("content/" + clientTradeSpec.ID + "/manifest.json already publishes " + clientTradeSpec.ID +
				" by hand; the server builds on the game's own table only. Remove the manual publication.")
		}
	}
	versions, err := cuBaseVersions(src)
	if err != nil {
		return nil, nil, err
	}
	client, err := cpReadClientTable(ps, clientTradeSpec, versions)
	if err != nil {
		return nil, nil, err
	}
	var added []json.RawMessage
	var ids []string
	seen := map[string]bool{}
	for _, r := range rows {
		id := r.key(clientTradeSpec.Key)
		if id == "" || client.knows(id) || seen[id] {
			continue
		}
		seen[id] = true
		if err := cpCheckRow("Offer "+id, r.raw, client); err != nil {
			return nil, nil, err
		}
		added = append(added, r.raw)
		ids = append(ids, id)
	}
	if len(added) == 0 {
		return nil, nil, nil
	}
	if len(added) > kMaxClientTradeOffers {
		return nil, nil, refuse(strconv.Itoa(len(added)) + " offers are unknown to the client; at most " +
			strconv.Itoa(kMaxClientTradeOffers) + " are published at once.")
	}
	t := client.publish(added, nil)
	t.info.Source = PathClientTrades
	return &t, ids, nil
}

// decodeTrades is the typed read of the cache.
func decodeTrades(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.AchievementTradeMst](text, clientTradeSpec.Wrapper)
	return err
}

// ValidateClientTrades returns the verdict startup would give on the server table text (the
// merge of the proposed override), for the admin's preview: through the validation memory.
func ValidateClientTrades(text []byte, mstRoot string, assetRoots []string, balanceRoot string) ClientTradesVerdict {
	if decodeTrades(text) != nil {
		return ClientTradesVerdict{}
	}
	t, ids, err := judgeClientTrades(text, ClientUnitsSource{MstRoot: mstRoot, AssetRoots: assetRoots, BalanceRoot: balanceRoot, memo: true})
	if err != nil {
		return ClientTradesVerdict{Error: refusalText(err)}
	}
	if t == nil {
		return ClientTradesVerdict{}
	}
	return ClientTradesVerdict{Offers: ids, Table: t.info}
}

// refusalText returns the sentence of a refusal, or a plain one for another error.
func refusalText(err error) string {
	var r *overlayRefusal
	if errors.As(err, &r) {
		return r.msg
	}
	return "The client's Merit Shop table could not be built: " + err.Error()
}

// GetClientTradesStatus returns the report of the last startup.
func GetClientTradesStatus() ClientTradesStatus {
	clientTradesState.Lock()
	defer clientTradesState.Unlock()
	return clientTradesState.status
}

// resetClientTradesForTest forgets the published table (ResetClientUnitsForTest calls it).
func resetClientTradesForTest() {
	clientTradesState.Lock()
	defer clientTradesState.Unlock()
	clientTradesState.loaded, clientTradesState.status, clientTradesState.table = false, ClientTradesStatus{}, nil
}

// clientTradesNote is the cache's MergedMstText hook (hooks.go): at the first load of
// achievement_trade_mst.json, text is the table merged with its override (merged false: no
// override, or a rejected one, and nothing is read).
func clientTradesNote(mstRoot, file string, text []byte, merged bool) {
	if file != clientTradeSpec.File {
		return
	}
	clientTradesLoad.Lock()
	defer clientTradesLoad.Unlock()
	clientTradesState.Lock()
	done := clientTradesState.loaded
	clientTradesState.Unlock()
	if done {
		return
	}
	var status ClientTradesStatus
	var table *clientTable
	defer func() {
		clientTradesState.Lock()
		clientTradesState.loaded, clientTradesState.status, clientTradesState.table = true, status, table
		clientTradesState.Unlock()
	}()
	if !merged || decodeTrades(text) != nil {
		// No override, or one the cache will not take (it serves the image, which the
		// client knows).
		return
	}
	status.Present = true
	t, ids, err := judgeClientTrades(text, ClientUnitsSource{MstRoot: mstRoot, AssetRoots: ClientAssetRoots(), BalanceRoot: BalanceRoot()})
	if err != nil {
		status.Error = refusalText(err)
		logger().Warn("forge: Merit Shop not published to the client: " + status.Error +
			" The server sells the offers of " + PathClientTrades + "; those the client's table lacks stay hidden from it.")
		return
	}
	status.Applied = true
	if t == nil {
		return
	}
	table, status.Offers, status.Table = t, ids, t.info
	shown := ids
	if len(shown) > 8 {
		shown = append(shown[:8:8], "…")
	}
	logger().Info("forge: Merit Shop published to the client: " + strconv.Itoa(len(ids)) + " offer(s) its table lacks (" +
		strings.Join(shown, ", ") + "), " + t.info.ID + " v" + strconv.Itoa(int(t.info.Version)) + " (+" + strconv.Itoa(t.info.Added) + ")")
}

// clientTradeTables returns the published table (ClientUnitTables adds it), nil: none.
func clientTradeTables() []ClientTableInfo {
	clientTradesState.Lock()
	defer clientTradesState.Unlock()
	if clientTradesState.table == nil {
		return nil
	}
	return []ClientTableInfo{clientTradesState.table.info}
}

// clientTradePart returns a part of the published table (ClientUnitPart).
func clientTradePart(name string) (data []byte, file string, ok bool) {
	clientTradesState.Lock()
	defer clientTradesState.Unlock()
	if clientTradesState.table == nil {
		return nil, "", false
	}
	return tablePart([]clientTable{*clientTradesState.table}, name)
}
