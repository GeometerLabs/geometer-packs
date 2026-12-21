// From dedun/core/ledger/account.go, 5 Dec 2026; changes: module path renamed; removed KindFunding and FundingAccount.

package ledger

import (
	"errors"
	"fmt"
	"strings"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// ErrInvalidAccount is wrapped by every account validation and parse failure.
var ErrInvalidAccount = errors.New("ledger: invalid account")

// AccountKind is the closed set of account types. Each kind fixes which
// parameters an account carries and its canonical string form.
type AccountKind string

// Account kinds, with their canonical forms. <instrument> is a canonical
// instrument ID (see core/instrument) whose venue prefix must equal <venue>.
const (
	// KindCash is a venue wallet in one asset: cash/<venue>/<asset>. Its
	// postings must be in that asset. This is what a venue's balance
	// statement is compared with.
	KindCash AccountKind = "cash"
	// KindInventory is the counterparty side of trading an instrument whose
	// value changes hands at the trade: spot, where both legs of a trade
	// are assets, and options, where the premium is paid up front. It
	// carries the cost basis of the open position:
	// inventory/<venue>/<instrument>.
	KindInventory AccountKind = "inventory"
	// KindRealizedPnL is the profit and loss realised by trading an
	// instrument: pnl/realized/<venue>/<instrument>.
	KindRealizedPnL AccountKind = "pnl/realized"
	// KindLiquidation is the profit and loss realised when the venue
	// liquidates a position: liquidation/<venue>/<instrument>.
	KindLiquidation AccountKind = "liquidation"
	// KindSettlement is the profit and loss realised when a venue settles a
	// position, at delivery, expiry or a session settlement:
	// settlement/<venue>/<instrument>, or settlement/<venue> for a flow the
	// venue reports without an instrument.
	KindSettlement AccountKind = "settlement"
	// KindFees is every fee charged, in the asset it was charged in:
	// fees/<venue>.
	KindFees AccountKind = "fees"
	// KindInterest is borrowing and lending interest: interest/<venue>.
	KindInterest AccountKind = "interest"
	// KindCapital is the owner's capital, the counterparty of deposits and
	// withdrawals: capital/<venue>.
	KindCapital AccountKind = "capital"
	// KindShortfall is a memo account: the implementation shortfall
	// (Perold, 1988) of an instrument's fills against the arrival price,
	// the price when the decision that sent the order was made:
	// shortfall/<venue>/<instrument>. A debit is a cost (bought above, or
	// sold below, the arrival price) and a credit a gain. It is posted
	// against KindShortfallContra in the fill's own entry, so the pair
	// always nets to zero: it moves no cash and no P&L, which the fill's
	// price already carries, and only makes slippage visible in the books.
	KindShortfall AccountKind = "shortfall"
	// KindShortfallContra is the other side of every KindShortfall
	// posting: shortfall-contra/<venue>/<instrument>.
	KindShortfallContra AccountKind = "shortfall-contra"
)

// instrumentUse says whether a kind's accounts carry an instrument.
type instrumentUse uint8

const (
	noInstrument instrumentUse = iota
	requiredInstrument
	optionalInstrument
)

// kindShape describes the parameters of an account kind. ok is false for an
// unknown kind.
func kindShape(k AccountKind) (asset bool, inst instrumentUse, ok bool) {
	switch k {
	case KindCash:
		return true, noInstrument, true
	case KindInventory, KindRealizedPnL, KindLiquidation, KindShortfall, KindShortfallContra:
		return false, requiredInstrument, true
	case KindSettlement:
		return false, optionalInstrument, true
	case KindFees, KindInterest, KindCapital:
		return false, noInstrument, true
	}
	return false, noInstrument, false
}

// allKinds lists every kind in a fixed order, for parsing.
func allKinds() []AccountKind {
	return []AccountKind{
		KindCash, KindInventory, KindRealizedPnL, KindLiquidation, KindSettlement,
		KindFees, KindInterest, KindCapital, KindShortfall, KindShortfallContra,
	}
}

// Valid reports whether k is a defined kind.
func (k AccountKind) Valid() bool {
	_, _, ok := kindShape(k)
	return ok
}

// Account identifies one ledger account. Only the fields its Kind uses are
// set; Validate rejects the rest. Accounts are comparable and usable as map
// keys.
type Account struct {
	Kind       AccountKind
	Venue      string
	Asset      money.Asset
	Instrument instrument.ID
}

// CashAccount is the venue wallet for one asset.
func CashAccount(venue string, asset money.Asset) Account {
	return Account{Kind: KindCash, Venue: venue, Asset: asset}
}

// InventoryAccount is the cost-basis contra account of an instrument.
func InventoryAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindInventory, Venue: venue, Instrument: id}
}

// RealizedPnLAccount is the trading profit and loss of an instrument.
func RealizedPnLAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindRealizedPnL, Venue: venue, Instrument: id}
}

// LiquidationAccount is the liquidation profit and loss of an instrument.
func LiquidationAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindLiquidation, Venue: venue, Instrument: id}
}

// SettlementAccount is the settlement profit and loss of an instrument, or of
// the venue when id is empty.
func SettlementAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindSettlement, Venue: venue, Instrument: id}
}

// FeesAccount is the venue's fees.
func FeesAccount(venue string) Account { return Account{Kind: KindFees, Venue: venue} }

// InterestAccount is the venue's interest.
func InterestAccount(venue string) Account { return Account{Kind: KindInterest, Venue: venue} }

// CapitalAccount is the owner's capital held at the venue.
func CapitalAccount(venue string) Account { return Account{Kind: KindCapital, Venue: venue} }

// ShortfallAccount is the memo of an instrument's implementation shortfall.
func ShortfallAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindShortfall, Venue: venue, Instrument: id}
}

// ShortfallContraAccount is the other side of ShortfallAccount.
func ShortfallContraAccount(venue string, id instrument.ID) Account {
	return Account{Kind: KindShortfallContra, Venue: venue, Instrument: id}
}

// String returns the canonical form, such as "cash/binance/USDT". An account
// that does not validate still formats, for error messages.
func (a Account) String() string {
	var b strings.Builder
	b.WriteString(string(a.Kind))
	b.WriteByte('/')
	b.WriteString(a.Venue)
	if a.Asset != "" {
		b.WriteByte('/')
		b.WriteString(string(a.Asset))
	}
	if a.Instrument != "" {
		b.WriteByte('/')
		b.WriteString(string(a.Instrument))
	}
	return b.String()
}

// Validate checks that the account's kind is defined, that it carries
// exactly the parameters its kind uses, and that each is well formed.
func (a Account) Validate() error {
	assetUsed, inst, ok := kindShape(a.Kind)
	if !ok {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalidAccount, string(a.Kind))
	}
	if err := validVenue(a.Venue); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalidAccount, a, err)
	}
	switch {
	case assetUsed:
		if err := a.Asset.Validate(); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidAccount, a, err)
		}
	case a.Asset != "":
		return fmt.Errorf("%w: %s: a %s account has no asset", ErrInvalidAccount, a, a.Kind)
	}
	switch {
	case inst == noInstrument && a.Instrument != "":
		return fmt.Errorf("%w: %s: a %s account has no instrument", ErrInvalidAccount, a, a.Kind)
	case inst == requiredInstrument && a.Instrument == "":
		return fmt.Errorf("%w: %s: a %s account needs an instrument", ErrInvalidAccount, a, a.Kind)
	}
	if a.Instrument != "" {
		if err := validInstrument(a.Venue, a.Instrument); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidAccount, a, err)
		}
	}
	return nil
}

// ParseAccount reads the canonical form written by Account.String and
// validates the result. It accepts nothing else, so a parsed account always
// formats back to its input.
func ParseAccount(s string) (Account, error) {
	for _, kind := range allKinds() {
		rest, found := strings.CutPrefix(s, string(kind)+"/")
		if !found {
			continue
		}
		assetUsed, inst, _ := kindShape(kind)
		parts := strings.Split(rest, "/")
		account := Account{Kind: kind, Venue: parts[0]}
		parts = parts[1:]
		if assetUsed {
			if len(parts) == 0 {
				return Account{}, fmt.Errorf("%w: %q lacks an asset", ErrInvalidAccount, s)
			}
			account.Asset, parts = money.Asset(parts[0]), parts[1:]
		}
		if inst != noInstrument && len(parts) > 0 {
			account.Instrument, parts = instrument.ID(parts[0]), parts[1:]
		}
		if len(parts) != 0 {
			return Account{}, fmt.Errorf("%w: %q has extra segments", ErrInvalidAccount, s)
		}
		if err := account.Validate(); err != nil {
			return Account{}, err
		}
		if account.String() != s {
			return Account{}, fmt.Errorf("%w: %q is not in canonical form", ErrInvalidAccount, clip(s))
		}
		return account, nil
	}
	return Account{}, fmt.Errorf("%w: %q has no known kind", ErrInvalidAccount, clip(s))
}

// MarshalText encodes the account in canonical form.
func (a Account) MarshalText() ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	return []byte(a.String()), nil
}

// UnmarshalText decodes the canonical form.
func (a *Account) UnmarshalText(text []byte) error {
	parsed, err := ParseAccount(string(text))
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}

// validVenue checks a lower-case venue name: letters and digits joined by
// single dashes, matching core/instrument.
func validVenue(venue string) error {
	if venue == "" {
		return errors.New("venue is required")
	}
	previousDash := true
	for i := 0; i < len(venue); i++ {
		c := venue[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			previousDash = false
		case c == '-' && !previousDash:
			previousDash = true
		default:
			return fmt.Errorf("venue %q must be lower-case letters and digits joined by single dashes", venue)
		}
	}
	if previousDash {
		return fmt.Errorf("venue %q ends with a dash", venue)
	}
	return nil
}

// validInstrument checks that an instrument ID is printable, free of the
// account separator, and belongs to venue: canonical IDs start "venue:".
func validInstrument(venue string, id instrument.ID) error {
	for i := 0; i < len(id); i++ {
		if c := id[i]; c <= ' ' || c == '/' || c >= 0x7f {
			return fmt.Errorf("instrument %q has a character that is not allowed in an account", clip(string(id)))
		}
	}
	if !strings.HasPrefix(string(id), venue+":") {
		return fmt.Errorf("instrument %q does not belong to venue %q", clip(string(id)), venue)
	}
	return nil
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}
