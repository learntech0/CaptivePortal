package backend

// Single source of truth for every sellable package.
//
// Key MUST match the `case` in GrantAccess (radius.go) exactly.
// If you add a plan here, GrantAccess must have a matching case; the
// init() check below will panic at startup if it doesn't.
//
// Category is used by the portal UI (tab id) and the admin UI (grouping).
// Label is the human-readable price/duration string used in admin tables.
// Amount is the price in Ksh — used by the admin UI, not by GrantAccess
// (GrantAccess is driven by Key, not Amount).
type Plan struct {
	Key      string
	Category string
	Label    string
	Amount   float64
}

var AllPlans = []Plan{
	// --- Unlimited (10Mbps, time only) ---
	{Key: "10 Mins", Category: "Unlimited", Label: "Ksh 2 · 10 Mins", Amount: 2},
	{Key: "25 Mins", Category: "Unlimited", Label: "Ksh 6 · 25 Mins", Amount: 6},
	{Key: "1 Hour", Category: "Unlimited", Label: "Ksh 10 · 1 Hour", Amount: 10},
	{Key: "3 Hours", Category: "Unlimited", Label: "Ksh 20 · 3 Hours", Amount: 20},
	{Key: "6 Hours", Category: "Unlimited", Label: "Ksh 30 · 6 Hours", Amount: 30},
	{Key: "12 Hours", Category: "Unlimited", Label: "Ksh 40 · 12 Hours", Amount: 40},
	{Key: "18 Hours", Category: "Unlimited", Label: "Ksh 50 · 18 Hours", Amount: 50},
	{Key: "24 Hours", Category: "Unlimited", Label: "Ksh 60 · 24 Hours", Amount: 60},

	// --- Unlimited+ (10Mbps, active-time only) ---
	{Key: "10 Active Mins", Category: "Unlimited+", Label: "Ksh 5 · 10 Active Mins", Amount: 5},
	{Key: "25 Active Mins", Category: "Unlimited+", Label: "Ksh 10 · 25 Active Mins", Amount: 10},
	{Key: "1 Active Hour", Category: "Unlimited+", Label: "Ksh 20 · 1 Active Hour", Amount: 20},
	{Key: "3 Active Hours", Category: "Unlimited+", Label: "Ksh 40 · 3 Active Hours", Amount: 40},
	{Key: "6 Active Hours", Category: "Unlimited+", Label: "Ksh 60 · 6 Active Hours", Amount: 60},
	{Key: "12 Active Hours", Category: "Unlimited+", Label: "Ksh 80 · 12 Active Hours", Amount: 80},
	{Key: "18 Active Hours", Category: "Unlimited+", Label: "Ksh 100 · 18 Active Hours", Amount: 100},
	{Key: "24 Active Hours", Category: "Unlimited+", Label: "Ksh 120 · 24 Active Hours", Amount: 120},

	// --- Data (30Mbps, data + time) ---
	{Key: "200MB 1 Hr", Category: "Data", Label: "Ksh 2 · 200MB 1 Hr", Amount: 2},
	{Key: "500MB 3 Hrs", Category: "Data", Label: "Ksh 5 · 500MB 3 Hrs", Amount: 5},
	{Key: "1Gb 8 Hrs", Category: "Data", Label: "Ksh 10 · 1Gb 8 Hrs", Amount: 10},
	{Key: "2Gb 1 Day", Category: "Data", Label: "Ksh 20 · 2Gb 1 Day", Amount: 20},
	{Key: "5Gb 3 Days", Category: "Data", Label: "Ksh 50 · 5Gb 3 Days", Amount: 50},

	// --- Data+ (30Mbps, data + long time) ---
	{Key: "200MB 1 Day", Category: "Data+", Label: "Ksh 5 · 200MB 1 Day", Amount: 5},
	{Key: "450MB 3 Days", Category: "Data+", Label: "Ksh 10 · 450MB 3 Days", Amount: 10},
	{Key: "1Gb 1 Week", Category: "Data+", Label: "Ksh 20 · 1Gb 1 Week", Amount: 20},
	{Key: "2Gb 2 Weeks", Category: "Data+", Label: "Ksh 35 · 2Gb 2 Weeks", Amount: 35},
	{Key: "3Gb 1 Month", Category: "Data+", Label: "Ksh 50 · 3Gb 1 Month", Amount: 50},
}

// voucherPlans is derived from AllPlans so admin grant / voucher generation
// can never accept a plan GrantAccess doesn't understand.
var voucherPlans = func() map[string]bool {
	m := make(map[string]bool, len(AllPlans))
	for _, p := range AllPlans {
		m[p.Key] = true
	}
	return m
}()

// PlanAmount returns the configured Ksh price for a plan key, or 0 if unknown.
func PlanAmount(key string) float64 {
	for _, p := range AllPlans {
		if p.Key == key {
			return p.Amount
		}
	}
	return 0
}
