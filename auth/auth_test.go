package auth

import (
	"context"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eldelto/core/internal/collections"
	. "github.com/eldelto/core/internal/testutils"
	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/google/uuid"
	"pgregory.net/rapid"
)

// TODO: Tests to implement
//
// Capability
// - RequireUser
// - RequireRead
// - RequireWrite
//
// Service
// - Login
// - SendMagicLink

func setup(t *testing.T) (*storage.Storage, *Service, *web.StubMailer) {
	path := filepath.Join(os.TempDir(), "auth-test.db")
	store := storage.Require(t.Context(), path)
	t.Cleanup(func() { store.Close() })

	host, err := url.Parse("localhost:9999")
	if err != nil {
		t.Fatal(err)
	}

	mailer := &web.StubMailer{}
	defaultSender, err := mail.ParseAddress("no-reply@thy.computer")
	if err != nil {
		t.Fatal(err)
	}

	config := Config{
		Host:          host,
		DefaultSender: defaultSender,
	}
	service := NewService(config, store, mailer, InviteTemplate, MagicLinkTemplate)

	return store, service, mailer
}

func generateUUID() *rapid.Generator[uuid.UUID] {
	return rapid.Custom(func(t *rapid.T) uuid.UUID {
		bs := rapid.SliceOfN(rapid.Byte(), 16, 16).Draw(t, "UUID bytes")
		var id [16]byte
		copy(id[:], bs[:16])
		return uuid.UUID(id)
	})
}

func generateEmail() *rapid.Generator[mail.Address] {
	return rapid.Custom(func(t *rapid.T) mail.Address {
		raw := rapid.StringMatching(`[a-zA-Z0-9]+@[a-zA-Z0-9]+\.[a-zA-Z]+`).
			Draw(t, "raw E-mail")
		email, err := mail.ParseAddress(raw)
		if err != nil {
			t.Fatalf("E-mail generator: raw=%q, err=%v", raw, err)
		}
		return *email
	})
}

func generateDuration() *rapid.Generator[time.Duration] {
	return rapid.Custom(func(t *rapid.T) time.Duration {
		return time.Duration(rapid.Int64Min(int64(time.Second)).Draw(t, "duration"))
	})
}

func generateUser() *rapid.Generator[User] {
	return rapid.Custom(func(t *rapid.T) User {
		return User{
			ID:    storage.UserID(generateUUID().Draw(t, "ID")),
			Email: generateEmail().Draw(t, "Email"),
			Role:  generateRole().Draw(t, "Role"),
		}
	})
}

func TestIssueCapability(t *testing.T) {
	store, _, _ := setup(t)
	now := time.Now()

	rapid.Check(t, func(t *rapid.T) {
		var (
			err      error
			capID    CapabilityID
			cap      *Capability
			user     = generateUser().Draw(t, "user")
			scopes   = generateScopes().Draw(t, "scopes")
			validFor = generateDuration().Draw(t, "validFor")
		)

		s := Scopes{}
		s.Add(PermissionWrite, NewResource("/user", user.ID.String()))
		err =
			AsServiceUser(s, func(ctx context.Context) error {
				return store.Write(func(tx storage.WriteTx) error {
					capID, cap, err = IssueCapability(ctx, tx, user, scopes, validFor)
					return err
				})
			})

		AssertNoError(t, err, "issue capability")
		AssertNotEquals(t, uuid.UUID{}, capID, "capability ID is not empty")
		AssertEquals(t, cap.UserID, user.ID, "user IDs match")
		AssertEquals(t, serviceUser.ID, cap.CreatedByID, "creator IDs match")
		AssertEquals(t, scopes, cap.Scopes, "scopes match")
		AssertEquals(t, true, now.Before(cap.ValidUntil), "valid until is in the future")
		AssertEquals(t, true, cap.Valid(), "capability is valid")
	})
}

func TestLoginBench(t *testing.T) {
	store, service, mailer := setup(t)

	type codeData struct {
		code       string
		usageCount int
	}

	rapid.Check(t, func(t *rapid.T) {
		mailer.Reset()

		emails := rapid.SliceOfNDistinct(generateEmail(), 1, 2, rapid.ID).Draw(t, "E-mails")
		mailSet := collections.SetFromSlice(emails)

		ctx := context.Background()
		for _, email := range emails {
			err := store.Write(func(tx storage.WriteTx) error {
				createUserAsAdmin(t, tx, email.Address)
				return service.sendMagicLink(ctx, tx, email)
			})
			AssertNoError(t, err, "send magic link")
		}

		AssertEquals(t, len(emails), len(mailer.SentMails), "sent E-mail count")

		codes := map[mail.Address]codeData{}
		for _, mail := range mailer.SentMails {
			code := extractCodeFromEmail(mail.Content)
			AssertNotNil(t, code, "E-mail short code")

			codes[mail.To] = codeData{code: *code}
		}

		fakeCount := rapid.IntRange(1, 100).Draw(t, "fake count")
		fakeCodes := rapid.SliceOfNDistinct(rapid.String(), fakeCount, fakeCount,
			rapid.ID).Draw(t, "fake codes")
		fakeEmails := rapid.SliceOfNDistinct(generateEmail().
			Filter(func(m mail.Address) bool {
				return !mailSet.Contains(m)
			}), fakeCount, fakeCount, rapid.ID).Draw(t, "fake E-mails")

		for i := range fakeCount {
			codes[fakeEmails[i]] = codeData{code: fakeCodes[i]}
		}

		for range 2 {
			for _, email := range emails {
				for codeEmail, codeData := range codes {
					err := store.Write(func(tx storage.WriteTx) error {
						_, _, err := service.login(ctx, tx, email, codeData.code)
						return err
					})
					if err == nil {
						codeData.usageCount++
						codes[codeEmail] = codeData
					}
				}
			}
		}

		for email, codeData := range codes {
			if mailSet.Contains(email) {
				AssertEquals(t, 1, codeData.usageCount,
					"code usage for "+email.Address)
			} else {
				AssertEquals(t, 0, codeData.usageCount,
					"code usage for fake E-mail "+email.Address)
			}
		}
	})
}

// TODO: Test provisionUser
// - No other user can login as someone else
// - Invite for admin only

// func TestLogout(t *testing.T) {
// 	store, service, _ := setup(t)

// 	rapid.Check(t, func(t *rapid.T) {
// 		user := generateUser().Draw(t, "user")
// 		caps := rapid.SliceOf(
// 			generateCapabilityFor(user)).Draw(t, "capabilities")

// 		// TODO:
// 		// - Store caps
// 		// - Assert caps via listCapsForUser
// 		// - Logout
// 		// - Assert caps via listCapsForUser are all revoked
// 	})
// }
