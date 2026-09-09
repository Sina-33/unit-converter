package domain

// Role is an organization-scoped role. Workspace-level grants are deliberately
// not modelled yet: one axis of authorization that is always enforced beats two
// that are only sometimes checked.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

var roleRank = map[Role]int{
	RoleViewer: 1,
	RoleMember: 2,
	RoleAdmin:  3,
	RoleOwner:  4,
}

func (r Role) Valid() bool { _, ok := roleRank[r]; return ok }

// AtLeast reports whether r carries at least the privilege of min.
func (r Role) AtLeast(min Role) bool { return roleRank[r] >= roleRank[min] }

// Permission is a capability checked at the service boundary.
type Permission string

const (
	PermWorkspaceRead    Permission = "workspace:read"
	PermWorkspaceWrite   Permission = "workspace:write"
	PermDocumentRead     Permission = "document:read"
	PermDocumentWrite    Permission = "document:write"
	PermDocumentDelete   Permission = "document:delete"
	PermMissionRead      Permission = "mission:read"
	PermMissionCreate    Permission = "mission:create"
	PermMissionCancel    Permission = "mission:cancel"
	PermApprovalDecide   Permission = "approval:decide"
	PermDiagnosticsRead  Permission = "diagnostics:read"
	PermAuditRead        Permission = "audit:read"
	PermMemberManage     Permission = "member:manage"
	PermIntegrationWrite Permission = "integration:write"
)

// minRole is the least-privileged role that holds each permission. Anything not
// listed is owner-only by default, so adding a permission without deciding its
// role fails closed.
var minRole = map[Permission]Role{
	PermWorkspaceRead:   RoleViewer,
	PermDocumentRead:    RoleViewer,
	PermMissionRead:     RoleViewer,
	PermDocumentWrite:   RoleMember,
	PermMissionCreate:   RoleMember,
	PermMissionCancel:   RoleMember,
	PermApprovalDecide:  RoleMember,
	PermWorkspaceWrite:  RoleAdmin,
	PermDocumentDelete:  RoleAdmin,
	PermDiagnosticsRead: RoleAdmin,
	PermAuditRead:       RoleAdmin,
	PermMemberManage:    RoleAdmin,

	PermIntegrationWrite: RoleOwner,
}

// Can reports whether the role holds the permission.
func (r Role) Can(p Permission) bool {
	min, ok := minRole[p]
	if !ok {
		return r == RoleOwner
	}
	return r.AtLeast(min)
}
