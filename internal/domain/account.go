package domain

// Why a confirmation ended.
const (
	IdentityJoined = "identity_joined"
	RightLost      = "right_lost"
	Removed        = "removed"
	OwnerChanged   = "owner_changed"
	Renewed        = "renewed"
)

// Account is one that the owner confirmed, or that waits for it. Times are in milliseconds, and 0 is never.
type Account struct {
	User        string
	ConfirmedBy string
	ConfirmedAt int64
	// AskedAt is when it was first refused.
	AskedAt int64
	// ProviderBy and ProviderAt say who changed a sign-in provider after the confirmation, and when.
	ProviderBy string
	ProviderAt int64
}
