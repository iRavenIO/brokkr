package states

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/authz"
	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/errs"

	"github.com/iRavenIO/brokkr/internal/domain"
)

func TestCallBack_OnlyForward(t *testing.T) {
	authz.RegisterRole("owner", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check", "brokkr.block")
	owner := credential.Caller{User: "me", Role: "owner"}
	for state, want := range map[string][2]string{
		domain.Offered:   {"", ""},
		domain.Checked:   {"", ""},
		domain.Withdrawn: {"version_state", ""},
		domain.Blocked:   {"version_state", "version_state"},
	} {
		v := domain.Version{State: state}
		to, err := Withdraw(owner, v, MayWithdraw)
		require.Equal(t, want[0], code(err), state)
		require.Equal(t, domain.Withdrawn, to)
		require.Equal(t, want[1], code(Block(owner, v)), state)
	}
	_, err := Withdraw(owner, domain.Version{State: domain.Offered}, func(credential.Caller, domain.Version) error { return errs.New("not_found") })
	require.Equal(t, "not_found", code(err))
}

func TestCallBack_Who(t *testing.T) {
	authz.RegisterRole("owner", "brokkr.entries.read", "brokkr.publish", "brokkr.entries.manage", "brokkr.check", "brokkr.block")
	authz.RegisterRole("developer", "brokkr.entries.read", "brokkr.publish")
	mine, others := domain.Version{Publisher: "me", State: domain.Checked}, domain.Version{Publisher: "other", State: domain.Checked}
	for name, c := range map[string]struct {
		caller                    credential.Caller
		withdraws, all, blocksOwn bool
	}{
		"owner":     {credential.Caller{User: "me", Role: "owner"}, true, true, true},
		"developer": {credential.Caller{User: "me", Role: "developer"}, true, false, false},
		"guest":     {credential.Caller{User: "me", Attrs: map[string]string{publishAttribute: "true"}}, true, false, false},
		"nobody":    {credential.Caller{User: "me"}, false, false, false},
	} {
		require.Equal(t, c.withdraws, MayWithdraw(c.caller, mine) == nil, name)
		require.Equal(t, c.all, MayWithdraw(c.caller, others) == nil, name)
		require.Equal(t, c.blocksOwn, Block(c.caller, mine) == nil, name)
	}
}

// What nobody checked stays hidden from the other members also after it was called back.
func TestMayRead_AfterACallBack(t *testing.T) {
	authz.RegisterRole("reader", "brokkr.entries.read")
	reader, at := credential.Caller{User: "me", Role: "reader"}, int64(1)
	for _, state := range []string{domain.Withdrawn, domain.Blocked} {
		require.False(t, MayRead(reader, domain.Version{State: state}), state)
		require.True(t, MayRead(reader, domain.Version{State: state, CheckedAt: &at}), state)
	}
}
