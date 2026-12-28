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

	return &Service{
		config:            config,
		store:             store,
		mailer:            mailer,
		inviteTemplate:    inviteTemplate,
		magicLinkTemplate: magicLinkTemplate,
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

func findUserByEmail(ctx context.Context, tx storage.ReadTx, email mail.Address) (*User, error) {
	cap, err := FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("find user by E-mail: err=%w", err)
	}

	if err := cap.Requires(PermissionRead, userEmailResource(email)); err != nil {
		return nil, err
	}

	return storage.LoadFunc[*User](tx, userBucket, func(u *User) bool {
		return u.Email.Address == email.Address && !u.Deleted()
	})
}

func determineUserRole(tx storage.ReadTx) (Role, error) {
	// TODO: This does not work as expected.
	count, err := storage.Count(tx, userBucket)
	if err != nil {
		return 0, err
	}

	fmt.Printf("count=%d\n", count)

	if count == 0 {
		return RoleAdmin, nil
	}
	return RoleUser, nil
}

func createUser(ctx context.Context, tx storage.WriteTx,
	email mail.Address) (*User, error) {
	cap, err := FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("create user: err=%w", err)
	}

	if err := cap.Requires(PermissionWrite, "/admin/user"); err != nil {
		return nil, err
	}

	user, err := findUserByEmail(ctx, tx, email)
	if err == nil {
		return user, nil
	}

	id, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("create user ID: err=%w", err)
	}

	role, err := determineUserRole(tx)
	if err != nil {
		return nil, fmt.Errorf("create user ID: err=%w", err)
	}

	user = &User{
		ID:    storage.UserID(id),
		Email: email,
		Role:  role,
	}

	if err := storage.Store(tx, userBucket, user, user.ID); err != nil {
		return nil, fmt.Errorf("create user: err=%w", err)
	}

	return user, nil
}

func createUserScopes(u *User) Scopes {
	scopes := Scopes{}
	switch u.Role {
	case RoleUser:
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String()))
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String(), "**"))
		scopes.Add(PermissionRead, NewResource("user", "me"))

	case RoleAdmin:
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String()))
		scopes.Add(PermissionOwner, NewResource("user", u.ID.String(), "**"))
		scopes.Add(PermissionRead, NewResource("user", "me"))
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
	cap, err := FromContext(ctx)
	if err != nil {
		return fmt.Errorf("invite: err=%w", err)
	}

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

// TODO: Move to user file?
func (s *Service) ensureActive(ctx context.Context, tx storage.WriteTx, u *User) error {
	if u.Status == StatusActive {
		return nil
	}

	u.Status = StatusActive
	return updateUser(ctx, tx, *u)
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

	cap, err := FromContext(ctx)
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("login: err=%w", err)
	}

	if err := cap.Requires(PermissionWrite, userEmailResource(email, "login")); err != nil {
		return CapabilityID{}, nil, err
	}

	user, err := findUserByEmail(ctx, tx, email)
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("login: err=%w", err)
	}

	scopes := Scopes{}
	scopes.Add(PermissionWrite, adminUserResource(user.ID))
	err = AsServiceUser(scopes, func(ctx context.Context) error {
		return s.ensureActive(ctx, tx, user)
	})
	if err != nil {
		return CapabilityID{}, nil, fmt.Errorf("login: err=%w", err)
	}

	var capabilityID CapabilityID
	scopes = Scopes{}
	scopes.Add(PermissionWrite, userResource(user.ID))
	err = AsServiceUser(scopes, func(ctx context.Context) error {
		scopes = createUserScopes(user)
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
	cap, err := FromContext(ctx)
	if err != nil {
		return fmt.Errorf("logout: err=%w", err)
	}

	if err := cap.Requires(PermissionWrite, userResource(id, "logout")); err != nil {
		return err
	}

	return revokeAllUserCapabilities(tx, cap.User)
}

func (s *Service) LoginRedirect(ctx context.Context) string {
	cap, err := FromContext(ctx)
	if err != nil {
		return s.config.LoginPath
	}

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
	// TODO: Move the cache so we return the full Capability for the session ID?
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
				log.Println(err)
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

			capCtx, err := FromContext(ctx)
			if err != nil {
				log.Printf("retrieve capability context: ID=%q, resource=%q, err=%v",
					capID, r.URL.String(), err)
				redirectToLogin(w, r, s.config.LoginPath)
				return
			}

			if err := capCtx.Requires(PermissionRead, Resource(r.URL.Path)); err != nil {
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
// - Revoke login token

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
