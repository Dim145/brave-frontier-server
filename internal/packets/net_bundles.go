package packets

import "strconv"

// Written by hand, outside the KDL schemas (Go extension X15, shop, batch B4:
// docs/web/shop.md § 7). This file is not generated: cmd/genpackets only compares the
// *_gen.go files.
//
// The three blocks of the native bundles of the Shop menu, which the Global 2.19.6.0 client
// reads in any response (GameResponseParser::getResponseObject) and which neither the C++
// nor the schemas describe:
//   - 7itHlDro: BundlePacksCategoryInfoResponse::readParam (0xe20c00), the categories;
//   - K72eC4nz: BundlePacksInfoResponse::readParam (0xe2042c), the bundles;
//   - yT8fs6jL: BundlePacksItemsInfoResponse::readParam (0xe21468), their contents.
//
// All values go out as strings: the client reads them via CommonUtils::StrToInt, StrToLong
// or as is. Each parser empties its list at the FIRST key of the FIRST object, and adds an
// object at its LAST key: an empty array therefore empties nothing on the client side. An
// empty block is never written (AppendBundleBlocks writes nothing without a category).

// BundleCategory is a category of the Shop menu (7itHlDro), an image of the
// "bundle_list" list.
type BundleCategory struct {
	ID    string // T2bifltU: the id (read back by StrToInt)
	Image string // In7lGGLn: the image, a path in the game content ("/bundleshop/… .png")
	Order int64  // 2r4EoNt4: the display order
	// fru8e2rL: the bundles of the category, "101001,102001" (CommonUtils::splitInt, ",").
	BundleIDs string
	Start     int64 // qA7M9EjP: start, Unix seconds (StrToLong)
	// SzV0Nps7: end, Unix seconds. ShopTopScene::updateEvent sends BundleCategoryRefresh
	// every 2 seconds as long as an end has passed on the phone's clock.
	End int64
}

// BundlePack is a bundle (K72eC4nz).
type BundlePack struct {
	ID          int64  // j10diyl9: the id, sent back as is by BundlePurchase
	Name        string // 23L78yG5
	Desc        string // b5z9dFdk
	Order       int64  // XuJL4pc5
	Start       string // qA7M9EjP: "2006-01-02 15:04:05"
	End         string // SzV0Nps7: same format, read by mktime (local time of the phone)
	TopTimer    bool   // v7xaO3qi: timer at the top
	Cost        int64  // h1g93csR: the cost in gems (0: free)
	Image       string // l8DijpA5
	Icon        string // u5W8kvoT: a file of /bundle/ (BundlePurchaseScene::downloadFiles)
	TimeLeft    int64  // u3bDi9sT: seconds left; 0 or less: "expired" on tap
	Remaining   int64  // uK391dP3: purchases left; 0: "sold out" on tap
	IapProduct  string // wXTxs50z: empty, the gems path (otherwise Google Play)
	TargetID    string // Ku193P3d
	TargetImage string // 2kd932d9
}

// BundlePackItem is one content of a bundle (yT8fs6jL), a gift code.
type BundlePackItem struct {
	BundleID     int64  // j10diyl9
	Type         int64  // h0K7wjeH: the present_type (3 zel, 4 item, 6 unit…)
	ItemID       int64  // kixHbe54
	Qty          int64  // ad3c72d9
	Param        string // 2kd649bD
	Subscription int64  // b63Hk2lT : 0
}

// BundleBlocks holds the three blocks of a response.
type BundleBlocks struct {
	Categories []BundleCategory
	Packs      []BundlePack
	Items      []BundlePackItem
}

// Empty reports whether there is nothing to send.
func (b *BundleBlocks) Empty() bool { return b == nil || len(b.Categories) == 0 }

// appendStrInt appends an integer in quotes (`"12"`).
func appendStrInt(b []byte, n int64) []byte {
	b = append(b, '"')
	b = strconv.AppendInt(b, n, 10)
	return append(b, '"')
}

func (v *BundleCategory) appendJSON(b []byte) []byte {
	b = append(b, `{"T2bifltU":`...)
	b = appendString(b, v.ID)
	b = append(b, `,"In7lGGLn":`...)
	b = appendString(b, v.Image)
	b = append(b, `,"2r4EoNt4":`...)
	b = appendStrInt(b, v.Order)
	b = append(b, `,"fru8e2rL":`...)
	b = appendString(b, v.BundleIDs)
	b = append(b, `,"qA7M9EjP":`...)
	b = appendStrInt(b, v.Start)
	b = append(b, `,"SzV0Nps7":`...)
	b = appendStrInt(b, v.End)
	return append(b, '}')
}

func (v *BundlePack) appendJSON(b []byte) []byte {
	timer := int64(0)
	if v.TopTimer {
		timer = 1
	}
	b = append(b, `{"j10diyl9":`...)
	b = appendStrInt(b, v.ID)
	b = append(b, `,"23L78yG5":`...)
	b = appendString(b, v.Name)
	b = append(b, `,"b5z9dFdk":`...)
	b = appendString(b, v.Desc)
	b = append(b, `,"XuJL4pc5":`...)
	b = appendStrInt(b, v.Order)
	b = append(b, `,"qA7M9EjP":`...)
	b = appendString(b, v.Start)
	b = append(b, `,"SzV0Nps7":`...)
	b = appendString(b, v.End)
	b = append(b, `,"v7xaO3qi":`...)
	b = appendStrInt(b, timer)
	b = append(b, `,"h1g93csR":`...)
	b = appendStrInt(b, v.Cost)
	b = append(b, `,"l8DijpA5":`...)
	b = appendString(b, v.Image)
	b = append(b, `,"u5W8kvoT":`...)
	b = appendString(b, v.Icon)
	b = append(b, `,"u3bDi9sT":`...)
	b = appendStrInt(b, v.TimeLeft)
	b = append(b, `,"uK391dP3":`...)
	b = appendStrInt(b, v.Remaining)
	b = append(b, `,"wXTxs50z":`...)
	b = appendString(b, v.IapProduct)
	b = append(b, `,"Ku193P3d":`...)
	b = appendString(b, v.TargetID)
	b = append(b, `,"2kd932d9":`...)
	b = appendString(b, v.TargetImage)
	return append(b, '}')
}

func (v *BundlePackItem) appendJSON(b []byte) []byte {
	b = append(b, `{"j10diyl9":`...)
	b = appendStrInt(b, v.BundleID)
	b = append(b, `,"h0K7wjeH":`...)
	b = appendStrInt(b, v.Type)
	b = append(b, `,"kixHbe54":`...)
	b = appendStrInt(b, v.ItemID)
	b = append(b, `,"ad3c72d9":`...)
	b = appendStrInt(b, v.Qty)
	b = append(b, `,"2kd649bD":`...)
	b = appendString(b, v.Param)
	// The last key of the object: the client adds it to its list at the last key read.
	b = append(b, `,"b63Hk2lT":`...)
	b = appendStrInt(b, v.Subscription)
	return append(b, '}')
}

// AppendBundleBlocks appends the three members
// `"7itHlDro":[…],"K72eC4nz":[…],"yT8fs6jL":[…]`, without braces or leading comma; nothing
// when blocks is empty (no category).
func AppendBundleBlocks(b []byte, blocks *BundleBlocks) []byte {
	if blocks.Empty() {
		return b
	}
	b = append(b, `"7itHlDro":[`...)
	for i := range blocks.Categories {
		if i > 0 {
			b = append(b, ',')
		}
		b = blocks.Categories[i].appendJSON(b)
	}
	b = append(b, `],"K72eC4nz":[`...)
	for i := range blocks.Packs {
		if i > 0 {
			b = append(b, ',')
		}
		b = blocks.Packs[i].appendJSON(b)
	}
	b = append(b, `],"yT8fs6jL":[`...)
	for i := range blocks.Items {
		if i > 0 {
			b = append(b, ',')
		}
		b = blocks.Items[i].appendJSON(b)
	}
	return append(b, ']')
}

// InjectBundleBlocks returns the response body (a JSON object) with the three blocks added at
// the end of the object; body unchanged when blocks is empty (identical to the C++: empty
// overlay or no native offer). false if body is not an object.
func InjectBundleBlocks(body string, blocks *BundleBlocks) (string, bool) {
	if blocks.Empty() {
		return body, true
	}
	n := len(body)
	if n < 2 || body[0] != '{' || body[n-1] != '}' {
		return body, false
	}
	b := make([]byte, 0, n+512)
	b = append(b, body[:n-1]...)
	if n > 2 {
		b = append(b, ',')
	}
	b = AppendBundleBlocks(b, blocks)
	return string(append(b, '}')), true
}

// TeamInfoWithBundles returns `{"fEi17cnx":[team],<blocks>}`, the response of BundlePurchase:
// the header (gems, number of gifts) and the up-to-date blocks.
func TeamInfoWithBundles(team *UserTeamInfo, blocks *BundleBlocks) string {
	b := append([]byte(nil), `{"fEi17cnx":`...)
	b = appendSingle(b, team)
	if !blocks.Empty() {
		b = append(b, ',')
		b = AppendBundleBlocks(b, blocks)
	}
	return string(append(b, '}'))
}
