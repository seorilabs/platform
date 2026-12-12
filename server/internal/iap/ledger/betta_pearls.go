package ledger

import (
	"context"
	"regexp"
	"sort"

	"github.com/seorilabs/platform/server/internal/fspath"
	"github.com/seorilabs/platform/server/internal/iap/domain"
	"github.com/seorilabs/platform/server/internal/platformerr"
	"github.com/seorilabs/platform/server/internal/store"
)

const BettaAppID = "betta-raising"
const bettaStarterPack = "betta_raising_starter_pack"

type bettaPearlProduct struct {
	entitlement string
	sku         string
	immediate   int
	daily       int
}

// 같은 SKU의 지급량은 판매 기간 동안 유지한다. 새 지급량은 새 SKU를 사용한다.
var bettaPearlProducts = [...]bettaPearlProduct{
	{"betta_raising_pearl_1", "betta_raising_pearl_1", 100, 0},
	{"betta_raising_pearl_2", "betta_raising_pearl_2", 330, 0},
	{"betta_raising_pearl_3", "betta_raising_pearl_3", 1300, 0},
	{"betta_raising_pearl_4", "betta_raising_pearl_4", 2800, 0},
	{bettaStarterPack, bettaStarterPack, 900, 0},
	{"pearl_monthly_pass", "betta_raising_monthly_pass", 300, 70},
}

type BettaPearls struct {
	PaidPearls       int  `json:"paidPearls"`
	StarterPurchased bool `json:"starterPurchased"`
	StarterReserved  bool `json:"starterReserved"`
}

type BettaPearlSpend struct {
	RequestID       string `json:"requestId" firestore:"requestId"`
	Action          string `json:"action" firestore:"action"`
	PaidPearls      int    `json:"paidPearls" firestore:"paidPearls"`
	SaveFingerprint string `json:"saveFingerprint" firestore:"saveFingerprint"`
}

type BettaPearlSpendReceipt struct {
	RequestID string      `json:"requestId"`
	Spent     int         `json:"spent"`
	Applied   bool        `json:"applied"`
	Wallet    BettaPearls `json:"wallet"`
}

type bettaPearlSpendDoc struct {
	Request  BettaPearlSpend `firestore:"request"`
	Rejected bool            `firestore:"rejected"`
}

var (
	bettaSpendID         = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	bettaSaveFingerprint = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func (r BettaPearlSpend) valid() bool {
	limit := 0
	switch r.Action {
	case "summon_single", "transcend":
		limit = 100
	case "summon_ten":
		limit = 900
	}
	return r.PaidPearls > 0 && r.PaidPearls <= limit &&
		bettaSpendID.MatchString(r.RequestID) && bettaSaveFingerprint.MatchString(r.SaveFingerprint)
}

func isBettaPurchasePlatform(platform domain.Platform) bool {
	return platform == domain.PlatformAppStore || platform == domain.PlatformGooglePlay
}

func bettaStarterPurchased(sources map[string]domain.Source, except string) bool {
	for key, source := range sources {
		if key != except && isBettaPurchasePlatform(source.Platform) && source.ProductID == bettaStarterPack &&
			(source.State == domain.StateActive || !source.ActivatedAt.IsZero()) {
			return true
		}
	}
	return false
}

func bettaPearlCapacity(product bettaPearlProduct, source domain.Source) int {
	if !isBettaPurchasePlatform(source.Platform) || source.ProductID != product.sku || source.State != domain.StateActive {
		return 0
	}
	// 이용권 기간이 끝나도 구매 source가 활성인 동안 이미 받은 진주는 남는다.
	// 환불·샌드박스 초기화가 source를 회수하면 남은 지급분도 회수한다.
	return product.immediate + product.daily*source.ContentUnitsConsumed
}

type bettaFundingDoc struct {
	path    fspath.Path
	product bettaPearlProduct
	doc     entitlementDoc
}

func (l *Ledger) readBettaFunding(tx *store.Tx, puid string) ([]bettaFundingDoc, BettaPearls, error) {
	docs := make([]bettaFundingDoc, 0, len(bettaPearlProducts))
	wallet := BettaPearls{}
	for _, product := range bettaPearlProducts {
		path, err := l.paths.internalEntitlement(puid, product.entitlement)
		if err != nil {
			return nil, wallet, err
		}
		doc, err := l.readEntitlement(tx, path, product.entitlement)
		if err != nil {
			return nil, wallet, err
		}
		docs = append(docs, bettaFundingDoc{path, product, doc})
		if product.entitlement == bettaStarterPack {
			wallet.StarterPurchased = bettaStarterPurchased(doc.Sources, "")
		}
		for _, source := range doc.Sources {
			if source.BettaPearlsSpent < 0 || source.ContentUnitsConsumed < 0 ||
				(product.daily > 0 && source.ContentUnitsConsumed > 30) {
				return nil, BettaPearls{}, platformerr.New(platformerr.CodeLedgerStateInvalid, "진주 지급 기록을 확인해 주세요")
			}
			wallet.PaidPearls += max(0, bettaPearlCapacity(product, source)-source.BettaPearlsSpent)
		}
	}
	if !wallet.StarterPurchased {
		path, err := l.paths.bettaStarterReservation(contentRequestDigest(puid))
		if err != nil {
			return nil, BettaPearls{}, err
		}
		id, err := readBettaStarterReservation(tx, path)
		if err != nil {
			return nil, BettaPearls{}, err
		}
		wallet.StarterReserved = id != ""
	}
	return docs, wallet, nil
}

func (l *Ledger) BettaPearls(ctx context.Context, puid string) (BettaPearls, error) {
	if l.appID != BettaAppID || puid == "" || !l.env.Valid() {
		return BettaPearls{}, platformerr.New(platformerr.CodeProductNotAllowed, "베타 진주 잔액을 사용할 수 없어요")
	}
	var wallet BettaPearls
	err := l.store.RunTransaction(ctx, func(_ context.Context, tx *store.Tx) error {
		var err error
		_, wallet, err = l.readBettaFunding(tx, puid)
		return err
	})
	return wallet, err
}

func (l *Ledger) SpendBettaPearls(ctx context.Context, puid string, req BettaPearlSpend) (BettaPearlSpendReceipt, error) {
	if l.appID != BettaAppID || puid == "" || !l.env.Valid() || !req.valid() {
		return BettaPearlSpendReceipt{}, platformerr.New(platformerr.CodeRequestInvalid, "진주 사용 요청을 확인해 주세요")
	}
	requestPath, err := l.paths.bettaPearlSpend(contentRequestDigest(puid + "\x00" + req.RequestID))
	if err != nil {
		return BettaPearlSpendReceipt{}, err
	}
	var receipt BettaPearlSpendReceipt
	var rejected bool
	err = l.store.RunTransaction(ctx, func(_ context.Context, tx *store.Tx) error {
		rejected = false
		exists, snapshot, err := tx.Exists(requestPath)
		if err != nil {
			return err
		}
		docs, wallet, err := l.readBettaFunding(tx, puid)
		if err != nil {
			return err
		}
		receipt = BettaPearlSpendReceipt{RequestID: req.RequestID, Spent: req.PaidPearls, Wallet: wallet}
		if exists {
			var previous bettaPearlSpendDoc
			if err := snapshot.DataTo(&previous); err != nil {
				return err
			}
			if previous.Request != req {
				return platformerr.New(platformerr.CodeBettaPearlSpendMismatch, "같은 요청의 진주 사용 내용이 달라요")
			}
			rejected = previous.Rejected
			return nil
		}
		if wallet.PaidPearls < req.PaidPearls {
			// 실패도 보존한다. 응답이 끊긴 뒤 충전·재시도를 해도 이전 요청은 차감하지 않는다.
			rejected = true
			return tx.Create(requestPath, bettaPearlSpendDoc{Request: req, Rejected: true})
		}
		// 출처와 요청 증거를 함께 저장한다. 결제 재검증과 계정 이전에서도 이미 쓴
		// 진주가 돌아오지 않게 한다. IAP 불변식 5, 8.
		remaining := req.PaidPearls
		for _, entry := range docs {
			if remaining == 0 {
				break
			}
			keys := make([]string, 0, len(entry.doc.Sources))
			for key := range entry.doc.Sources {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			before := remaining
			for _, key := range keys {
				source := entry.doc.Sources[key]
				units := min(remaining, max(0, bettaPearlCapacity(entry.product, source)-source.BettaPearlsSpent))
				source.BettaPearlsSpent += units
				entry.doc.Sources[key] = source
				remaining -= units
				if remaining == 0 {
					break
				}
			}
			if remaining != before {
				if err := tx.Set(entry.path, entry.doc); err != nil {
					return err
				}
			}
		}
		if err := tx.Create(requestPath, bettaPearlSpendDoc{Request: req}); err != nil {
			return err
		}
		receipt.Applied = true
		receipt.Wallet.PaidPearls -= req.PaidPearls
		return nil
	})
	if err == nil && rejected {
		err = platformerr.New(platformerr.CodeBettaPearlsInsufficient, "유료 진주가 부족해요")
	}
	return receipt, err
}
