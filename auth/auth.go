package auth

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"path"
	"time"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/validate"
	"github.com/eldelto/core/web"
	"github.com/google/uuid"
)

const (
	loginTokenValidity = 24 * 30 * time.Hour // 30 days
	sessionCookieName  = "thy_session"
)

var (
	// TODO: Move to capabilities?
	serviceUserID = storage.UserID(uuid.Nil)
	serviceUser   = User{ID: serviceUserID}

	year = time.Hour * 24 * 365
)

type Config struct {
	Host          *url.URL
	DefaultSender *mail.Address
	LoginPath     string
	LoginRedirect func(cap CapabilityCtx) *url.URL
	AdminUser     *mail.Address
}

type Service struct {
	config            Config
	store             *storage.Storage
	mailer            web.Mailer
	inviteTemplate    *template.Template
	magicLinkTemplate *template.Template
}

func NewService(config Config, store *storage.Storage,
	mailer web.Mailer,
	inviteTemplate *template.Template,
	magicLinkTemplate *template.Template) *Service {
	store.RegisterBucket(storage.Bucket{
		Name:          userBucket,
		Retention:     1 * year,
		KeepRevisions: 1,
		PreCommitFuncs: []storage.PreCommitFunc{
			validate.BeforeCommit(&User{}),
		},
	})
	store.RegisterBucket(storage.Bucket{
		Name:          capabilityBucket,
		Retention:     1 * year,
		KeepRevisions: 0,
		PreCommitFuncs: []storage.PreCommitFunc{
			validate.BeforeCommit(&Capability{}),
		},
	})
	store.RegisterBucket(storage.Bucket{
		Name:          shortCodeBucket,
		Retention:     10 * time.Minute,
		KeepRevisions: 0,
		PreCommitFuncs: []storage.PreCommitFunc{
			validate.BeforeCommit(shortCodeCapability{}),
		},
	})

	// Defaults
	if config.LoginPath == "" {
		config.LoginPath = "/auth/login"
	}

	s := Service{
		config:            config,
		store:             store,
		mailer:            mailer,
		inviteTemplate:    inviteTemplate,
		magicLinkTemplate: magicLinkTemplate,
	}

	go s.provisionUsers()

	return &s
}

func (s *Service) provisionUsers() {
	// Skip provisioning if nothing is configured.
	if s.config.AdminUser == nil {
		return
	}

	scopes := Scopes{}
	scopes.Add(PermissionWrite, "/admin/user")
	scopes.Add(PermissionWrite, "/admin/user/*")
	scopes.Add(PermissionRead, "/user/*")
	err := AsServiceUser(scopes, func(ctx context.Context) error {
		return s.store.Write(func(tx storage.WriteTx) error {
			_, err := provisionUser(ctx, tx, *s.config.AdminUser, RoleAdmin)
			return err
		})
	})
	if err != nil {
		log.Printf("provision users: %v", err)
	}
}

func (s *Service) sendMagicLink(ctx context.Context, tx storage.WriteTx, email mail.Address) error {
	// Silently stop when we don't know the user.
	var user *User
	scopes := Scopes{}
	scopes.Add(PermissionRead, userEmailResource(email))
	err := AsServiceUser(scopes, func(ctx context.Context) error {
		u, err := findUserByEmail(ctx, tx, email)
		user = u
		return err
	})
	if err != nil {
		log.Printf("attempted signup for unknown user: email=%q err=%v",
			email.Address, err)
		return nil
	}

	// TODO: Move both AsServiceUser calls one layer up?
	var code string
	scopes = Scopes{}
	scopes.Add(PermissionWrite, userResource(user.ID))
	AsServiceUser(scopes, func(ctx context.Context) error {
		scopes := Scopes{}
		scopes.Add(PermissionWrite, userEmailResource(email).JoinPath("login"))
		scopes.Add(PermissionRead, userEmailResource(email))

		_, code, _, err = IssueShortLivedCapability(ctx, tx, *user, scopes)
		return err
	})

	return s.mailer.Send(*s.config.DefaultSender,
		email,
		s.magicLinkTemplate,
		code)
}

func userEmailResource(email mail.Address, parts ...string) Resource {
	parts = append([]string{email.Address}, parts...)
	path, err := url.JoinPath("/user", parts...)
	if err != nil {
		panic(err)
	}

	return Resource(path)
}

func createUserScopes(u *User) Scopes {
	scopes := Scopes{}

	if u.Role >= RoleUser {
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String()))
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String(), "**"))
		scopes.Add(PermissionRead, NewResource("user", "me"))
	}

	if u.Role >= RoleAdmin {
		scopes.Add(PermissionRead, NewResource("user", "*"))
		scopes.Add(PermissionWrite, NewResource("admin", "user"))
		scopes.Add(PermissionWrite, NewResource("admin", "user", "**"))
	}

	return scopes
}

type inviteData struct {
	Sender *User
	URL    *url.URL
}

// TODO: Move to user service?
func (s *Service) invite(ctx context.Context, tx storage.WriteTx, email mail.Address) error {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionWrite, "/admin/user"); err != nil {
		return err
	}

	if _, err := createUser(ctx, tx, email); err != nil {
		return fmt.Errorf("invite: err=%w", err)
	}

	data := inviteData{
		Sender: &cap.User,
		URL:    s.config.Host.JoinPath(s.config.LoginPath),
	}

	return s.mailer.Send(*s.config.DefaultSender,
		email, s.inviteTemplate, data)
}

func (s *Service) login(ctx context.Context, tx storage.WriteTx,
	email mail.Address, shortCode string) (CapabilityID, *Capability, error) {
	capability, err := findCapabilityByShortCode(tx, shortCode)
	if err != nil {
		return CapabilityID{}, nil, err
	}

	if err := RevokeCapability(tx, capability, serviceUser); err != nil {
		return CapabilityID{}, nil, fmt.Errorf("revoke login token: err=%w", err)
	}

	ctx, err = Set(ctx, tx, capability)
	if err != nil {
		return CapabilityID{}, nil, err
	}

	cap := FromContext(ctx)

	if err := cap.Requires(PermissionWrite, userEmailResource(email, "login")); err != nil {
		return CapabilityID{}, nil, err
	}

	user, err := findUserByEmail(ctx, tx, email)
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("login: err=%w", err)
	}

	var capabilityID CapabilityID
	scopes := Scopes{}
	scopes.Add(PermissionWrite, userResource(user.ID))
	err = AsServiceUser(scopes, func(ctx context.Context) error {
		scopes := createUserScopes(user)
		capabilityID, capability, err = IssueCapability(ctx, tx, *user, scopes,
			loginTokenValidity)
		return err
	})
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("login: err=%w", err)
	}

	return capabilityID, capability, nil
}

func listUserCapabilities(tx storage.ReadTx, id storage.UserID) ([]*Capability, error) {
	caps, err := storage.ListAll[*Capability](tx, capabilityBucket)
	if err != nil {
		return nil, fmt.Errorf("list user capabilities: err=%w, userID=%q", err, id)
	}

	// TODO: This is highly inefficient
	res := []*Capability{}
	for _, c := range caps {
		if c.UserID == id {
			res = append(res, c)
		}
	}

	return res, nil
}

func revokeAllUserCapabilities(tx storage.WriteTx, user User) error {
	caps, err := listUserCapabilities(tx, user.ID)
	if err != nil {
		return fmt.Errorf("revoke user capabilities: err=%w", err)
	}

	for _, c := range caps {
		if err := RevokeCapability(tx, c, user); err != nil {
			return fmt.Errorf("revoke user capabilities: err=%w, userID=%q", err, user.ID)
		}
	}

	return nil
}

func (s *Service) logout(ctx context.Context, tx storage.WriteTx,
	id storage.UserID) error {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionWrite, userResource(id, "logout")); err != nil {
		return err
	}

	return revokeAllUserCapabilities(tx, cap.User)
}

func (s *Service) LoginRedirect(ctx context.Context) string {
	cap := FromContext(ctx)

	f := s.config.LoginRedirect
	if f == nil {
		return path.Join("/user", "me")
	}

	return f(cap).String()
}

func (s *Service) setCapabilityCookie(w http.ResponseWriter, capID CapabilityID,
	cap Capability) {
	web.SetCookie(w, s.config.Host, sessionCookieName, capID.String(), cap.ValidUntil)
}

func redirectToLogin(w http.ResponseWriter, r *http.Request, path string) {
	web.RemoveCookie(w, sessionCookieName)
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (s *Service) fromCookie(r *http.Request) (CapabilityID, *Capability, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("no session cookie found: resource=%q, err=%w",
			r.URL.String(), err)
	}

	rawID, err := uuid.Parse(cookie.Value)
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("malformed capability ID: ID=%q, resource=%q, err=%w",
			cookie.Value, r.URL.String(), err)
	}
	capID := CapabilityID(rawID)

	hash := hash(capID)
	var cap *Capability
	err = s.store.Read(func(tx storage.ReadTx) error {
		cap, err = findCapability(tx, hash)
		if err != nil {
			return err
		}
		return err
	})
	if err != nil {
		return capID, cap, fmt.Errorf("set capability context: ID=%q, resource=%q, err=%w",
			capID, r.URL.String(), err)
	}

	return capID, cap, nil
}

func (s *Service) Middleware() func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capID, cap, err := s.fromCookie(r)
			if err != nil {
				redirectToLogin(w, r, s.config.LoginPath)
				return
			}

			ctx := r.Context()
			err = s.store.Read(func(tx storage.ReadTx) error {
				ctx, err = Set(ctx, tx, cap)
				return err
			})
			if err != nil {
				log.Printf("set capability context: ID=%q, resource=%q, err=%v",
					capID, r.URL.String(), err)
				redirectToLogin(w, r, s.config.LoginPath)
				return
			}

			capCtx := FromContext(ctx)
			if err := capCtx.Requires(PermissionRead, NewResource(r.URL.Path)); err != nil {
				log.Printf("missing read permissions: ID=%q, resource=%q, err=%v",
					capID, r.URL.String(), err)
				http.Redirect(w, r, "/error/forbidden", http.StatusSeeOther)
				return
			}

			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
		})
	}
}

// - Create long-lived capability for /user/:id/*

// Pros
// - One auth path for everything
// - New resources are automatically protected

// Cons
// - Permissions can't be dynamically changed, needs
//   re-authentication
// - Audiences & scopes are harder to manage

// TODO
// - Magic-link login
// - Passkeys
// - Permissions (admin, user)
// - Broadcast auth service discovery when enabled
// - Open login
// - Invite only
// - First user is admin
// - Self-service logout
// - Self-service deletion
// - Self-service data export
// - Admin user management

// Shares
// Read & write permissions
// Only the resource owner is allowed to create a share

// TODO: Findings from the auth review on 2026-12-31. Items marked with
// [x] were reproduced with a test, the others come from reading the code.
//
// 1. Access & secrets (logs everyone out once because of the new hash)
//
// - [x] Deleted and demoted users keep their access for up to 30 days
//   because scopes are fixed at login. Set should reject users that are
//   Deleted() and deleteUser as well as role changes should revoke all
//   capabilities of the user.
// - [x] Middleware logs the raw capability ID, which is the session
//   token. Log the hash or the user ID instead. The errors returned by
//   fromCookie contain it as well.
// - Short codes are stored in plaintext and are just the base64 encoded
//   capability ID. Store only a hash and hash the submitted code before
//   the lookup. If codes ever become short enough to type, use an HMAC
//   with a key outside of the DB and limit the attempts.
// - web.NewMailer falls back to StubMailer without SMTP credentials,
//   which logs whole E-mails including login codes. Refuse to start in
//   production instead.
// - Replace argon2 with SHA-256 in hash() and drop the LRU cache. The IDs
//   have 122 random bits, so a slow hash adds no protection, but every
//   made-up session cookie costs ~50 ms and 64 MB (denial of service).
//   It also makes up nearly all of the TestLoginBench runtime.
// - Use t.TempDir() for the test DBs instead of the shared auth-test.db.
//
// 2. Availability
//
// - POST /auth/login has no rate limit, so anyone can flood the inbox of
//   a known user and grow the DB.
// - E-mails are sent inside of the write transaction and smtp.SendMail
//   has no overall timeout, so a slow mail server blocks all writes. Send
//   them after the commit and with a timeout.
// - [x] Logout fails for everyone once a capability had no new revision
//   for a year. RunMaintenance deletes all its revisions but leaves the
//   empty nested bucket behind, which makes storage.ListAll return
//   ErrNotFound. Delete empty nested buckets during maintenance and skip
//   them in ListAll, ListFunc and LoadFunc. Also only revoke capabilities
//   that are still valid, otherwise old ones never expire.
// - Requests can trigger panics:
//   - [x] Missing form fields in web.ParseForm (works without a login)
//   - [x] Paths like "/", "/user/a*b" or "/user/a..b" in NewResource,
//     called by Middleware
//   - Unknown roles in ParseRole, called by adminUpdateUserHandler
//
// 3. Correctness
//
// - [x] Some E-mail addresses can't log in. Non-ASCII ones are rejected
//   because userEmailResource escapes them but NewResource unescapes
//   them again, '*' and '%' panic. Scoping by user ID would avoid this.
// - [x] E-mail addresses are neither normalised (case) nor unique,
//   updateUser accepts an address that is already taken.
// - [x] Overlapping wildcard scopes give random results because
//   prefixSearch returns the first match of a map iteration. The most
//   specific match should win.
// - sendMagicLink ignores the error of IssueShortLivedCapability and
//   would send an empty code.
// - ErrUnautorized has no error handler, so missing permissions in
//   handlers and a wrong E-mail in /auth/verify return a 500.
// - [x] /admin/user/ (trailing slash) is forbidden for admins.
//
// 4. Hardening
//
// - [x] IssueCapability doesn't limit the scopes to those of the issuer,
//   so a normal user's context can issue a capability for /admin/**. Not
//   reachable via a route today but the function is exported.
// - Login reveals which E-mail addresses exist, as known users get a
//   slower response and only they can run into mail errors.
// - Middleware only requires PermissionRead, even for POST, PUT and
//   DELETE. Handlers that forget their own check are exposed.
// - logout checks the permission for the passed ID but revokes the
//   capabilities of the current user.
// - The services set no HTTP server timeouts and have no explicit CSRF
//   check (http.CrossOriginProtection).
//
// 5. Missing features & cleanup
//
// - Logout always ends all sessions, there is no single-session logout.
// - StatusActive is never set and users with StatusDeletionPending are
//   never purged.
// - Money-Penny configures no AdminUser and mounts neither the admin nor
//   the /error routes, so there seems to be no way to create the first
//   user and forbidden requests redirect to a missing page.
// - findUserByEmail scans all users.
// - Missing tests: admin routes, expired capabilities, provisioning and
//   forbidden access.
