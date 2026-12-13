package auth

import (
	"errors"
	"slices"
)

// Plans and features.
//
// A plan (free, pro, ultra) says what an account has paid for; the role
// (admin, user) says whether it manages other people. They are separate on
// purpose: an admin is on some plan too, but gets every feature anyway.
//
// Every "may this account do X?" question goes through Can, on the server,
// and the page gets the same answer from /api/me (Features), so one table
// below decides it everywhere. Adding an ultra-only feature later is one
// line here plus the check where the feature lives.
const (
	PlanFree  = "free"
	PlanPro   = "pro"
	PlanUltra = "ultra"
)

const (
	FeaturePlaylists = "playlists" // make and play saved playlists
	FeatureNoAds     = "no_ads"    // listen without ads
)

// featurePlans lists, for each feature, the plans that include it.
var featurePlans = map[string][]string{
	FeaturePlaylists: {PlanPro, PlanUltra},
	FeatureNoAds:     {PlanPro, PlanUltra},
}

var errPlan = errors.New("plan must be free, pro or ultra")

// ValidPlan reports whether plan is one of free, pro, ultra.
func ValidPlan(plan string) bool {
	return plan == PlanFree || plan == PlanPro || plan == PlanUltra
}

// Can reports whether the account's plan (or admin role) includes a feature.
// It answers "has this account got it", not "may it act right now": being
// paused is checked separately (requireActive), as for everything else.
func (i Identity) Can(feature string) bool {
	if i.Role == "admin" {
		_, known := featurePlans[feature]
		return known
	}
	return slices.Contains(featurePlans[feature], i.Plan)
}

// Features lists the features the account may use, sorted (for /api/me).
func (i Identity) Features() []string {
	var out []string
	for feature := range featurePlans {
		if i.Can(feature) {
			out = append(out, feature)
		}
	}
	slices.Sort(out)
	return out
}
