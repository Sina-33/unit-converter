package domain

import "testing"

func TestRoleHierarchy(t *testing.T) {
	if !RoleOwner.AtLeast(RoleAdmin) || !RoleAdmin.AtLeast(RoleMember) || !RoleMember.AtLeast(RoleViewer) {
		t.Fatal("role ranking is not monotonic")
	}
	if RoleViewer.AtLeast(RoleMember) {
		t.Fatal("viewer must not outrank member")
	}
	if Role("superuser").Valid() {
		t.Fatal("unknown role must be invalid")
	}
}

func TestPermissions(t *testing.T) {
	cases := []struct {
		role Role
		perm Permission
		want bool
	}{
		{RoleViewer, PermMissionRead, true},
		{RoleViewer, PermMissionCreate, false},
		{RoleViewer, PermDocumentWrite, false},
		{RoleMember, PermMissionCreate, true},
		{RoleMember, PermDocumentDelete, false},
		{RoleMember, PermAuditRead, false},
		{RoleAdmin, PermDocumentDelete, true},
		{RoleAdmin, PermDiagnosticsRead, true},
		{RoleAdmin, PermIntegrationWrite, false},
		{RoleOwner, PermIntegrationWrite, true},
	}
	for _, c := range cases {
		if got := c.role.Can(c.perm); got != c.want {
			t.Errorf("%s.Can(%s) = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
}

// An unregistered permission must fail closed for every role but owner.
func TestUnknownPermissionFailsClosed(t *testing.T) {
	p := Permission("billing:refund")
	for _, r := range []Role{RoleViewer, RoleMember, RoleAdmin} {
		if r.Can(p) {
			t.Errorf("%s unexpectedly granted unregistered permission", r)
		}
	}
	if !RoleOwner.Can(p) {
		t.Error("owner should retain unregistered permissions")
	}
}

func TestMissionStatusTerminal(t *testing.T) {
	for _, s := range []MissionStatus{MissionCompleted, MissionFailed, MissionCancelled} {
		if !s.IsTerminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range []MissionStatus{MissionQueued, MissionPlanning, MissionRunning, MissionAwaitingApproval} {
		if s.IsTerminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
}
