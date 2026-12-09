// Tests for user account management.

package identity

import (
	"os"
	"path/filepath"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
)

// preferredEmailCase is a set of OAuth identities and the email to prefer.
type preferredEmailCase struct {
	name       string
	identities []identityv1.OAuthIdentity
	want       string
}

func TestUser(t *testing.T) {
	t.Parallel()

	t.Run("PreferredEmail", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []preferredEmailCase{
			{"no identity", nil, "user@example.com"},
			{"GitHub over Microsoft", []identityv1.OAuthIdentity{
				{Provider: identityv1.OAuthProviderMicrosoft, Email: "ms@example.com"},
				{Provider: identityv1.OAuthProviderGitHub, Email: "gh@example.com"},
			}, "gh@example.com"},
			{"identity without email", []identityv1.OAuthIdentity{
				{Provider: identityv1.OAuthProviderGitHub},
				{Provider: identityv1.OAuthProviderMicrosoft, Email: "ms@example.com"},
			}, "ms@example.com"},
			{"only identities without email", []identityv1.OAuthIdentity{{Provider: identityv1.OAuthProviderMicrosoft}}, "user@example.com"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				u := identityv1.User{Email: "user@example.com", OAuthIdentities: tc.identities}
				if got := PreferredEmail(&u); got != tc.want {
					t.Errorf("PreferredEmail() = %q, want %q", got, tc.want)
				}
			})
		}
	})
}

func TestUserStorage(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			valid := &identityv1.StoredUser{
				ID: ksid.ID(1), Email: "test@example.com", Quotas: identityv1.UserQuota{MaxOrganizations: 3},
				PasswordHash: "hash",
			}
			if err := valid.Validate(); err != nil {
				t.Errorf("Expected valid userStorage, got error: %v", err)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			zeroID := &identityv1.StoredUser{
				ID: ksid.ID(0), Email: "test@example.com", Quotas: identityv1.UserQuota{MaxOrganizations: 3},
				PasswordHash: "hash",
			}
			if err := zeroID.Validate(); err == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("empty email", func(t *testing.T) {
			t.Parallel()

			emptyEmail := &identityv1.StoredUser{
				ID: ksid.ID(1), Email: "", Quotas: identityv1.UserQuota{MaxOrganizations: 3},
				PasswordHash: "hash",
			}
			if err := emptyEmail.Validate(); err == nil {
				t.Error("Expected error for empty email")
			}
		})
		t.Run("invalid quota", func(t *testing.T) {
			t.Parallel()

			invalidQuota := &identityv1.StoredUser{
				ID: ksid.ID(1), Email: "test@example.com", Quotas: identityv1.UserQuota{MaxOrganizations: 0},
				PasswordHash: "hash",
			}
			if err := invalidQuota.Validate(); err == nil {
				t.Error("Expected error for invalid quota")
			}
		})
	})

	t.Run("Clone", func(t *testing.T) {
		t.Parallel()

		t.Run("with OAuthIdentities", func(t *testing.T) {
			t.Parallel()

			original := &identityv1.StoredUser{
				ID:    ksid.ID(1),
				Email: "test@example.com",
				OAuthIdentities: []identityv1.OAuthIdentity{
					{Provider: identityv1.OAuthProviderGoogle, ProviderID: "123"},
				},
				PasswordHash: "hash",
			}

			clone := original.Clone()

			clone.OAuthIdentities[0].Provider = "modified"
			if original.OAuthIdentities[0].Provider == "modified" {
				t.Error("Clone should not share OAuthIdentities slice")
			}
		})

		t.Run("nil OAuthIdentities", func(t *testing.T) {
			t.Parallel()

			noOAuth := &identityv1.StoredUser{
				ID: ksid.ID(1), Email: "test@example.com", Quotas: identityv1.UserQuota{MaxOrganizations: 3},
				PasswordHash: "hash",
			}
			cloneNoOAuth := noOAuth.Clone()
			if cloneNoOAuth.OAuthIdentities != nil {
				t.Error("Clone of nil OAuthIdentities should be nil")
			}
		})
	})
}

//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestUserService(t *testing.T) {
	t.Parallel()

	service, err := NewUserService(filepath.Join(t.TempDir(), "users.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}

	var user, user2 *identityv1.User

	t.Run("Create", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			var createErr error
			user, createErr = service.Create("test@example.com", "password123", "Test User", 0)
			if createErr != nil {
				t.Fatalf("Failed to create user: %v", createErr)
			}
			if user.Email != "test@example.com" {
				t.Errorf("Expected email test@example.com, got %s", user.Email)
			}
			if user.GetID().IsZero() {
				t.Error("Expected non-zero user ID")
			}
		})

		t.Run("empty email", func(t *testing.T) {
			_, createErr := service.Create("", "password123", "Test", 0)
			if createErr == nil {
				t.Error("Expected error for empty email")
			}
		})

		t.Run("empty password", func(t *testing.T) {
			_, createErr := service.Create("test2@example.com", "", "Test", 0)
			if createErr == nil {
				t.Error("Expected error for empty password")
			}
		})

		t.Run("duplicate", func(t *testing.T) {
			_, createErr := service.Create("test@example.com", "password456", "Another User", 0)
			if createErr == nil {
				t.Error("Expected error when creating duplicate user")
			}
		})
	})

	t.Run("Get", func(t *testing.T) {
		t.Run("existing", func(t *testing.T) {
			retrieved, getErr := service.Get(user.ID)
			if getErr != nil {
				t.Fatalf("Failed to get user: %v", getErr)
			}
			if retrieved.ID != user.ID {
				t.Errorf("Expected user ID %s, got %s", user.ID, retrieved.ID)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			_, getErr := service.Get(ksid.ID(0))
			if getErr == nil {
				t.Error("Expected error for zero ID")
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			_, getErr := service.Get(ksid.ID(99999))
			if getErr == nil {
				t.Error("Expected error for non-existent user")
			}
		})
	})

	t.Run("GetByEmail", func(t *testing.T) {
		t.Run("existing", func(t *testing.T) {
			byEmail, getErr := service.GetByEmail("test@example.com")
			if getErr != nil {
				t.Fatalf("Failed to get user by email: %v", getErr)
			}
			if byEmail.ID != user.ID {
				t.Errorf("Expected user ID %s, got %s", user.ID, byEmail.ID)
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			_, getErr := service.GetByEmail("nonexistent@example.com")
			if getErr == nil {
				t.Error("Expected error for non-existent email")
			}
		})
	})

	t.Run("Authenticate", func(t *testing.T) {
		t.Run("valid credentials", func(t *testing.T) {
			authenticatedUser, authErr := service.Authenticate("test@example.com", "password123")
			if authErr != nil {
				t.Fatalf("Authentication failed: %v", authErr)
			}
			if authenticatedUser.ID != user.ID {
				t.Errorf("Expected user ID %s, got %s", user.ID, authenticatedUser.ID)
			}
		})

		t.Run("wrong password", func(t *testing.T) {
			_, authErr := service.Authenticate("test@example.com", "wrongpassword")
			if authErr == nil {
				t.Error("Expected authentication to fail with wrong password")
			}
		})

		t.Run("non-existent user", func(t *testing.T) {
			_, authErr := service.Authenticate("nonexistent@example.com", "password")
			if authErr == nil {
				t.Error("Expected authentication to fail for non-existent user")
			}
		})
	})

	t.Run("Modify", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			modified, modErr := service.Modify(user.ID, func(u *identityv1.User) error {
				u.Name = "Modified Name"
				return nil
			})
			if modErr != nil {
				t.Fatalf("Modify failed: %v", modErr)
			}
			if modified.Name != "Modified Name" {
				t.Errorf("Expected name 'Modified Name', got %s", modified.Name)
			}
		})

		t.Run("zero ID", func(t *testing.T) {
			_, modErr := service.Modify(ksid.ID(0), func(u *identityv1.User) error {
				return nil
			})
			if modErr == nil {
				t.Error("Expected error for Modify with zero ID")
			}
		})

		t.Run("non-existent", func(t *testing.T) {
			_, modErr := service.Modify(ksid.ID(99999), func(u *identityv1.User) error {
				return nil
			})
			if modErr == nil {
				t.Error("Expected error for Modify with non-existent ID")
			}
		})
	})

	t.Run("Iter", func(t *testing.T) {
		// Create another user first
		user2, _ = service.Create("user2@example.com", "password", "User 2", 0)

		t.Run("all users", func(t *testing.T) {
			count := 0
			for u := range service.Iter(0) {
				count++
				if u.ID != user.ID && u.ID != user2.ID {
					t.Errorf("Unexpected user ID: %s", u.ID)
				}
			}
			if count != 2 {
				t.Errorf("Expected 2 users, got %d", count)
			}
		})

		t.Run("with startID", func(t *testing.T) {
			count := 0
			for range service.Iter(user.ID) {
				count++
			}
			if count != 1 {
				t.Errorf("Expected 1 user after startID, got %d", count)
			}
		})

		t.Run("early termination", func(t *testing.T) {
			count := 0
			for range service.Iter(0) {
				count++
				if count >= 1 {
					break
				}
			}
			if count != 1 {
				t.Errorf("Expected 1 user with early break, got %d", count)
			}
		})
	})

	t.Run("OAuth", func(t *testing.T) {
		oauthService, oauthErr := NewUserService(filepath.Join(t.TempDir(), "users.jsonl"), nil)
		if oauthErr != nil {
			t.Fatal(oauthErr)
		}

		oauthUser, oauthErr := oauthService.Create("oauth@example.com", "password123", "OAuth User", 0)
		if oauthErr != nil {
			t.Fatal(oauthErr)
		}

		_, oauthErr = oauthService.Modify(oauthUser.ID, func(u *identityv1.User) error {
			u.OAuthIdentities = append(u.OAuthIdentities, identityv1.OAuthIdentity{
				Provider:   identityv1.OAuthProviderGoogle,
				ProviderID: "google-123",
				Email:      "oauth@gmail.com",
			})
			return nil
		})
		if oauthErr != nil {
			t.Fatalf("Failed to add OAuth identity: %v", oauthErr)
		}

		t.Run("GetByOAuth existing", func(t *testing.T) {
			found, getErr := oauthService.GetByOAuth("google", "google-123")
			if getErr != nil {
				t.Fatalf("GetByOAuth failed: %v", getErr)
			}
			if found.ID != oauthUser.ID {
				t.Errorf("Expected user ID %s, got %s", oauthUser.ID, found.ID)
			}
		})

		t.Run("GetByOAuth non-existent provider", func(t *testing.T) {
			_, getErr := oauthService.GetByOAuth("github", "github-123")
			if getErr == nil {
				t.Error("Expected error for non-existent OAuth identity")
			}
		})

		t.Run("GetByOAuth wrong provider ID", func(t *testing.T) {
			_, getErr := oauthService.GetByOAuth("google", "wrong-id")
			if getErr == nil {
				t.Error("Expected error for wrong provider ID")
			}
		})

		t.Run("update OAuth identity", func(t *testing.T) {
			_, updateErr := oauthService.Modify(oauthUser.ID, func(u *identityv1.User) error {
				u.OAuthIdentities = []identityv1.OAuthIdentity{
					{Provider: identityv1.OAuthProviderMicrosoft, ProviderID: "ms-456", Email: "oauth@outlook.com"},
				}
				return nil
			})
			if updateErr != nil {
				t.Fatalf("Failed to update OAuth identity: %v", updateErr)
			}

			// Old identity should not be found
			_, getErr := oauthService.GetByOAuth("google", "google-123")
			if getErr == nil {
				t.Error("Expected old OAuth identity to be removed")
			}

			// New identity should be found
			found, getErr := oauthService.GetByOAuth("microsoft", "ms-456")
			if getErr != nil {
				t.Fatalf("GetByOAuth failed for new identity: %v", getErr)
			}
			if found.ID != oauthUser.ID {
				t.Errorf("Expected user ID %s, got %s", oauthUser.ID, found.ID)
			}
		})

		t.Run("MultipleIdentities", func(t *testing.T) {
			service, err := NewUserService(filepath.Join(t.TempDir(), "users.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}

			user, err := service.Create("multi@example.com", "password", "Multi OAuth User", 0)
			if err != nil {
				t.Fatal(err)
			}

			_, err = service.Modify(user.ID, func(u *identityv1.User) error {
				u.OAuthIdentities = []identityv1.OAuthIdentity{
					{Provider: identityv1.OAuthProviderGoogle, ProviderID: "google-123", Email: "user@gmail.com"},
					{Provider: identityv1.OAuthProviderGitHub, ProviderID: "github-456", Email: "user@github.com"},
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			googleUser, err := service.GetByOAuth("google", "google-123")
			if err != nil {
				t.Errorf("Failed to find user by Google identity: %v", err)
			} else if googleUser.ID != user.ID {
				t.Error("GetByOAuth(google) returned wrong user")
			}

			githubUser, err := service.GetByOAuth("github", "github-456")
			if err != nil {
				t.Errorf("Failed to find user by GitHub identity: %v", err)
			} else if githubUser.ID != user.ID {
				t.Error("GetByOAuth(github) returned wrong user")
			}

			_, err = service.GetByOAuth("twitter", "twitter-789")
			if err == nil {
				t.Error("Expected error for non-existent OAuth identity")
			}
		})

		t.Run("IdentityRemoval", func(t *testing.T) {
			service, err := NewUserService(filepath.Join(t.TempDir(), "users.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}

			user, err := service.Create("remove@example.com", "password", "Remove OAuth User", 0)
			if err != nil {
				t.Fatal(err)
			}

			_, err = service.Modify(user.ID, func(u *identityv1.User) error {
				u.OAuthIdentities = []identityv1.OAuthIdentity{
					{Provider: identityv1.OAuthProviderGoogle, ProviderID: "google-123"},
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			_, err = service.GetByOAuth("google", "google-123")
			if err != nil {
				t.Fatalf("Failed to find user by OAuth before removal: %v", err)
			}

			_, err = service.Modify(user.ID, func(u *identityv1.User) error {
				u.OAuthIdentities = nil
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			_, err = service.GetByOAuth("google", "google-123")
			if err == nil {
				t.Error("Expected error after OAuth identity was removed - index not updated!")
			}
		})
	})

	t.Run("Persistence", func(t *testing.T) {
		tablePath := filepath.Join(t.TempDir(), "users.jsonl")

		service1, svcErr := NewUserService(tablePath, nil)
		if svcErr != nil {
			t.Fatal(svcErr)
		}

		persistUser, createErr := service1.Create("persist@example.com", "password123", "Persist User", 0)
		if createErr != nil {
			t.Fatal(createErr)
		}

		_, modErr := service1.Modify(persistUser.ID, func(u *identityv1.User) error {
			u.OAuthIdentities = []identityv1.OAuthIdentity{
				{Provider: identityv1.OAuthProviderGoogle, ProviderID: "google-persist-123"},
				{Provider: identityv1.OAuthProviderGitHub, ProviderID: "github-persist-456"},
			}
			return nil
		})
		if modErr != nil {
			t.Fatal(modErr)
		}

		// Create new service instance (simulating restart)
		service2, svcErr := NewUserService(tablePath, nil)
		if svcErr != nil {
			t.Fatal(svcErr)
		}

		// Verify OAuth index is populated from loaded data
		found, getErr := service2.GetByOAuth("google", "google-persist-123")
		if getErr != nil {
			t.Fatalf("GetByOAuth failed for persisted OAuth identity: %v", getErr)
		}
		if found.ID != persistUser.ID {
			t.Errorf("Expected user ID %v, got %v", persistUser.ID, found.ID)
		}

		found2, getErr := service2.GetByOAuth("github", "github-persist-456")
		if getErr != nil {
			t.Fatalf("GetByOAuth failed for second persisted OAuth identity: %v", getErr)
		}
		if found2.ID != persistUser.ID {
			t.Errorf("Expected user ID %v, got %v", persistUser.ID, found2.ID)
		}
	})

	t.Run("GlobalAdmin", func(t *testing.T) {
		t.Run("FirstUserBecomesAdmin", func(t *testing.T) {
			service, err := NewUserService(filepath.Join(t.TempDir(), "users.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}

			firstUser, err := service.Create("first@example.com", "password123", "First User", 0)
			if err != nil {
				t.Fatalf("Failed to create first user: %v", err)
			}

			if !firstUser.IsGlobalAdmin {
				t.Error("First user should be a global admin")
			}

			secondUser, err := service.Create("second@example.com", "password123", "Second User", 0)
			if err != nil {
				t.Fatalf("Failed to create second user: %v", err)
			}

			if secondUser.IsGlobalAdmin {
				t.Error("Second user should NOT be a global admin")
			}

			thirdUser, err := service.Create("third@example.com", "password123", "Third User", 0)
			if err != nil {
				t.Fatalf("Failed to create third user: %v", err)
			}

			if thirdUser.IsGlobalAdmin {
				t.Error("Third user should NOT be a global admin")
			}
		})

		t.Run("PersistsAfterReload", func(t *testing.T) {
			userPath := filepath.Join(t.TempDir(), "users.jsonl")

			service1, err := NewUserService(userPath, nil)
			if err != nil {
				t.Fatal(err)
			}

			firstUser, err := service1.Create("first@example.com", "password123", "First User", 0)
			if err != nil {
				t.Fatalf("Failed to create first user: %v", err)
			}

			if !firstUser.IsGlobalAdmin {
				t.Fatal("First user should be global admin")
			}

			service2, err := NewUserService(userPath, nil)
			if err != nil {
				t.Fatalf("Failed to reload service: %v", err)
			}

			reloadedUser, err := service2.Get(firstUser.ID)
			if err != nil {
				t.Fatalf("Failed to get user after reload: %v", err)
			}

			if !reloadedUser.IsGlobalAdmin {
				t.Error("First user should still be global admin after reload")
			}

			secondUser, err := service2.Create("second@example.com", "password123", "Second User", 0)
			if err != nil {
				t.Fatalf("Failed to create second user: %v", err)
			}

			if secondUser.IsGlobalAdmin {
				t.Error("User created after reload should NOT be global admin")
			}
		})
	})

	//nolint:dupl // Each identity table has its own corrupt-file recovery test.
	t.Run("InvalidJSONL", func(t *testing.T) {
		t.Run("malformed JSON", func(t *testing.T) {
			tempDir := t.TempDir()
			jsonlPath := filepath.Join(tempDir, "invalid_users.jsonl")

			// Write invalid JSON to the file (malformed JSON)
			err := os.WriteFile(jsonlPath, []byte(`{"version":"1.0","columns":[]}
{"user":{"id":1,"email":"test@example.com"},"password_hash":"hash"}
{"user":{"id":2,"email":"test2@example.com"},"password_hash":"hash2"
`), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			_, err = NewUserService(jsonlPath, nil)
			if err == nil {
				t.Error("Expected error when loading invalid JSONL file")
			}
		})

		t.Run("malformed row with empty email", func(t *testing.T) {
			tempDir := t.TempDir()
			jsonlPath := filepath.Join(tempDir, "malformed_users.jsonl")

			// Write JSON with malformed row (missing required fields)
			err := os.WriteFile(jsonlPath, []byte(`{"version":"1.0","columns":[]}
{"user":{"id":1,"email":""},"password_hash":"hash"}
`), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			_, err = NewUserService(jsonlPath, nil)
			if err == nil {
				t.Error("Expected error when loading JSONL with invalid row (empty email)")
			}
		})

		t.Run("row with zero ID", func(t *testing.T) {
			tempDir := t.TempDir()
			jsonlPath := filepath.Join(tempDir, "zero_id_users.jsonl")

			// Write JSON with zero ID
			err := os.WriteFile(jsonlPath, []byte(`{"version":"1.0","columns":[]}
{"user":{"id":0,"email":"test@example.com"},"password_hash":"hash"}
`), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			_, err = NewUserService(jsonlPath, nil)
			if err == nil {
				t.Error("Expected error when loading JSONL with zero ID")
			}
		})
	})
	t.Run("Create/limit", func(t *testing.T) {
		usersFull := QuotaError{Resource: QuotaResourceUsers, Limit: 3}
		t.Run("restart recounts and limits apply at each admission", func(t *testing.T) {
			dir := t.TempDir()
			it := openIdentityTables(t, dir)
			for _, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
				if _, err := it.users.Create(email, "password", "User", 3); err != nil {
					t.Fatal(err)
				}
			}
			it = openIdentityTables(t, dir)
			if _, err := it.users.Create("d@example.com", "password", "User", 3); !isQuota(err, usersFull) {
				t.Fatalf("after restart: %v, want %v", err, &usersFull)
			}
			if _, err := it.users.Create("d@example.com", "password", "User", 4); err != nil {
				t.Fatalf("raised limit: %v", err)
			}
			lowered := QuotaError{Resource: QuotaResourceUsers, Limit: 2}
			if _, err := it.users.Create("e@example.com", "password", "User", 2); !isQuota(err, lowered) {
				t.Fatalf("lowered limit: %v, want %v", err, &lowered)
			}
			if it.users.Count() != 4 {
				t.Fatalf("lowering the limit changed existing users: %d", it.users.Count())
			}
			if _, err := it.users.Create("e@example.com", "password", "User", 0); err != nil {
				t.Fatalf("unlimited: %v", err)
			}
		})
	})
}
