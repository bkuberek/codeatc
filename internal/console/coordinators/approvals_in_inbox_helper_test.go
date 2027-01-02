package coordinators_test

import "github.com/bkuberek/codeatc/internal/store"

// approvalsInInbox sets the approvals_in_inbox setting, which the owner's Settings page changes.
func (r *rig) approvalsInInbox(on bool) {
	r.t.Helper()
	if _, err := r.st.ChangeSettings(r.t.Context(), map[string]any{store.SettingApprovalsInInbox: on}, "owner", nil); err != nil {
		r.t.Fatalf("set approvals_in_inbox: %v", err)
	}
}
