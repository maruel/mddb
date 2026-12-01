// Tests that encoding/json/v2 reads the identity rows released binaries wrote and rewrites their bytes.

package v1

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
)

func TestRows(t *testing.T) {
	t.Parallel()
	at := apitime.UnixMilli(1_763_844_580_123)
	quotas := storagev1.ResourceQuotas{MaxPages: -1, MaxStorageBytes: 1 << 30, MaxRecordsPerTable: 10, MaxAssetSizeBytes: 0, MaxTablesPerWorkspace: 5, MaxColumnsPerTable: 7}
	user := User{
		ID: ksid.ID(2), Email: "a@example.com", EmailVerified: true, Name: "A", IsGlobalAdmin: true,
		OAuthIdentities: []OAuthIdentity{{Provider: OAuthProviderGoogle, ProviderID: "g", Email: "a@example.com", AvatarURL: "https://example.com/a.png", LastLogin: at}, {Provider: OAuthProviderMicrosoft, ProviderID: "m"}},
		Quotas:          UserQuota{MaxOrganizations: 3},
		Settings: UserSettings{Theme: "dark", Language: "fr", LastActiveWorkspaces: []ksid.ID{4, 6}, NotificationPrefs: NotificationPreferences{Overrides: map[NotificationType]ChannelSet{
			NotifWSInvite: {Email: true}, NotifOrgInvite: {Web: true},
		}}},
		Created: at, Modified: at,
	}
	for name, row := range map[string]any{
		"EmailVerification":           &EmailVerification{ID: 2, UserID: 4, Email: "a@example.com", Token: "token", ExpiresAt: at, Created: at},
		"Notification":                &Notification{ID: 2, UserID: 4, Type: NotifMemberJoined, Title: "T", Body: "B", ResourceID: "r", ActorID: 6, Read: true, Created: at},
		"Notification/empty":          &Notification{ID: 2, UserID: 4, Type: NotifOrgInvite, Title: "T"},
		"Organization":                &Organization{ID: 2, Name: "O", BillingEmail: "b@example.com", Quotas: OrganizationQuotas{MaxWorkspacesPerOrg: 1, MaxMembersPerOrg: 2, MaxMembersPerWorkspace: 3, MaxTotalStorageBytes: 4}, Settings: OrganizationSettings{DefaultWorkspaceQuotas: quotas}, Created: at},
		"OrganizationInvitation":      &OrganizationInvitation{ID: 2, OrganizationID: 4, Email: "a@example.com", Role: OrgRoleAdmin, Token: "t", InvitedBy: 6, ExpiresAt: at, Created: at, ClaimedBy: 8, AcceptedAt: at},
		"OrganizationInvitation/open": &OrganizationInvitation{ID: 2, OrganizationID: 4, Role: OrgRoleMember, Token: "t", InvitedBy: 6, ExpiresAt: at, Created: at},
		"OrganizationMembership":      &OrganizationMembership{ID: 2, UserID: 4, OrganizationID: 6, Role: OrgRoleOwner, Created: at},
		"OrganizationMembership/role": &OrganizationMembership{ID: 2, UserID: 4, OrganizationID: 6, Role: OrgRoleAdmin, Created: at, RoleSince: at},
		"PushSubscription/legacy":     &PushSubscription{ID: 2, UserID: 4, Endpoint: "https://push.example.com", P256dh: "p", Auth: "a", Created: at},
		"PushSubscription/registered": &PushSubscription{ID: 2, UserID: 4, Endpoint: "https://push.example.com", P256dh: "p", Auth: "a", Created: at, SessionID: 6},
		"Session":                     &Session{ID: 2, UserID: 4, TokenHash: "h", DeviceInfo: "d", IPAddress: "203.0.113.5", CountryCode: "CA", Created: at, LastUsed: at, ExpiresAt: at, RevokedAt: at},
		"Session/live":                &Session{ID: 2, UserID: 4, TokenHash: "h", Created: at, LastUsed: at, ExpiresAt: at},
		"StoredUser":                  &StoredUser{User: user, PasswordHash: "hash"},
		"StoredUser/minimal":          &StoredUser{User: User{ID: 2, Email: "a@example.com", Name: "A"}},
		"Workspace":                   &Workspace{ID: 2, OrganizationID: 4, Name: "W", Quotas: quotas, Settings: WorkspaceSettings{AllowedDomains: []string{"example.com"}, PublicAccess: true, GitAutoPush: true}, GitRemote: GitRemote{URL: "https://github.com/o/r", Type: "github", AuthType: "github_app", InstallationID: 9, RepoOwner: "o", RepoName: "r", Branch: "main", SyncStatus: "idle", Created: at, LastSync: at}, Created: at},
		"Workspace/local":             &Workspace{ID: 2, OrganizationID: 4, Name: "W", Created: at},
		"WorkspaceInvitation":         &WorkspaceInvitation{ID: 2, WorkspaceID: 4, Email: "a@example.com", Role: WSRoleAdmin, Token: "t", InvitedBy: 6, ExpiresAt: at, Created: at, ClaimedBy: 8, AcceptedAt: at},
		"WorkspaceInvitation/open":    &WorkspaceInvitation{ID: 2, WorkspaceID: 4, Role: WSRoleAdmin, Token: "t", InvitedBy: 6, ExpiresAt: at, Created: at},
		"WorkspaceMembership":         &WorkspaceMembership{ID: 2, UserID: 4, WorkspaceID: 6, Role: WSRoleAdmin, Settings: WorkspaceMembershipSettings{Notifications: true}, Created: at},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote each row with this encoding/json v1 call.
			line, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			got := reflect.New(reflect.TypeOf(row).Elem()).Interface()
			if err := jsonv2.Unmarshal(line, got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, row) {
				t.Fatalf("v2 read %+v, want %+v", got, row)
			}
			rewritten, err := jsonv2.Marshal(got, jsonv2.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rewritten, line) {
				t.Fatalf("v2 wrote %s\nv1 wrote %s", rewritten, line)
			}
		})
	}
}
