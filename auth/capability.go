package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/validate"
	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/crypto/argon2"
)

var hashCash *lru.Cache[CapabilityID, CapabilityHash]

func init() {
	var err error
	hashCash, err = lru.New[CapabilityID, CapabilityHash](128)
	if err != nil {
		panic(err)
	}
}

type Role uint

const (
	RoleUser = Role(iota)
	RoleAdmin
)

func (r Role) String() string {
	switch r {
	case 0:
		return "user"
	case 1:
		return "admin"
	}

	panic(fmt.Errorf("unknown user role: role=%d", r))
}

func ParseRole(s string) Role {
	switch s {
	case "user":
		return 0
	case "admin":
		return 1
	}

	panic(fmt.Errorf("unknown user role: role=%q", s))
}

type Permission uint

const (
	PermissionNone = Permission(iota)
	PermissionRead
	PermissionWrite
	PermissionOwner
)

func (p Permission) String() string {
	switch p {
	case 0:
		return "none"
	case 1:
		return "read"
	case 2:
		return "write"
	case 3:
		return "owner"
	}

	panic(fmt.Errorf("unknown permission: permission=%d", p))
}

type Status uint

const (
	StatusPending = Status(iota)
	StatusActive
	StatusDeletionPending
)

func (r Status) String() string {
	switch r {
	case 0:
		return "pending"
	case 1:
		return "active"
	case 2:
		return "deletion pending"
	}

	panic(fmt.Errorf("unknown user status: status=%d", r))
}

func ParseStatus(s string) Status {
	switch s {
	case "pending":
		return 0
	case "active":
		return 1
	case "deletion pending":
		return 2
	}

	panic(fmt.Errorf("unknown user status: status=%q", s))
}

type contextKey string

const (
	AuthCtxKey = contextKey("auth")

	userBucket       = "auth.user"
	capabilityBucket = "auth.capability"
	shortCodeBucket  = "auth.shortCodeCapability"
)

var (
	ErrUnauthenticated  = errors.New("no authentication found")
	ErrUnautorized      = errors.New("unauthorized")
	ErrInvalidShortCode = errors.New("invalid short code")
)

// TODO: Move to user
type User struct {
	ID     storage.UserID
	Email  mail.Address
	Role   Role
	Status Status
}

func (u *User) BucketKey() []byte {
	return u.ID[:]
}

func (u *User) Validate() error {
	return errors.Join(
		validate.NotEmpty("email", u.Email.Address),
	)
}

func (u *User) Deleted() bool {
	return u.Status == StatusDeletionPending
}

type Resource string

func NewResource(parts ...string) Resource {
	for _, p := range parts {
		if strings.Contains(p, "..") {
			panic(fmt.Errorf("resource: segment can't contain reference to parent: parts=%q", parts))
		}
	}

	res, err := url.JoinPath("/", parts...)
	if err != nil {
		panic(fmt.Errorf("resource: invalid path: parts=%q, err=%w", parts, err))
	}

	res, err = url.PathUnescape(res)
	if err != nil {
		panic(fmt.Errorf("resource: parts=%q, err=%w", parts, err))
	}

	res = strings.TrimSpace(res)

	if strings.Trim(res, "/") == "" {
		panic(fmt.Errorf("resource: needs at least one non-empty segment: parts=%q, err=%w", parts, err))
	}

	if strings.Trim(res, "/*") == "" {
		panic(fmt.Errorf("resource: needs at least one non-wildcard segment: parts=%q, err=%w", parts, err))
	}

	switch strings.Count(res, "*") {
	case 0:
	case 1:
		if !strings.HasSuffix(res, "*") {
			panic(fmt.Errorf("resource: only postfix wildcards are allowed: parts=%q, err=%w", parts, err))
		}
	case 2:
		if !strings.HasSuffix(res, "**") {
			panic(fmt.Errorf("resource: only postfix wildcards are allowed: parts=%q, err=%w", parts, err))
		}

	default:
		panic(fmt.Errorf("resource: only a single postfix wildcard is allowed: parts=%q, err=%w", parts, err))
	}

	return Resource(res)
}

func (r Resource) JoinPath(parts ...string) Resource {
	parts = append([]string{string(r)}, parts...)
	return NewResource(parts...)
}

type Scopes map[Resource]Permission

func (s Scopes) Add(perm Permission, res Resource) {
	s[res] = perm
}

func prefixSearch(s Scopes, target Resource) *Permission {
	for res, perm := range s {
		if strings.HasSuffix(string(res), "/*") {
			// Is it a segment wildcard match?
			resPrefix := strings.TrimSuffix(string(res), "/*") + "/"
			targetTail := strings.TrimPrefix(string(target), resPrefix)
			if !strings.Contains(targetTail, "/") {
				return &perm
			}
		} else if strings.HasSuffix(string(res), "/**") {
			// Is it a path wildcard match?
			resPrefix := strings.TrimSuffix(string(res), "/**") + "/"
			targetTail := strings.TrimPrefix(string(target), resPrefix)
			if strings.HasPrefix(string(target), resPrefix) && targetTail != "" {
				return &perm
			}
		} else if res == target {
			// Is it a exact match?
			return &perm
		}
	}

	return nil
}

func (s Scopes) permissionFor(res Resource) *Permission {
	perm, ok := s[res]
	if !ok {
		return prefixSearch(s, res)
	}
	return &perm
}

type CapabilityID uuid.UUID

func (id CapabilityID) String() string {
	return uuid.UUID(id).String()
}

func (id CapabilityID) ShortCode() string {
	// TODO: Use cryptographic random alpha-numeric
	return base64.RawURLEncoding.EncodeToString(id[:])
}

type CapabilityHash []byte

type Capability struct {
	Hash        CapabilityHash
	CreatedByID storage.UserID
	UserID      storage.UserID
	ValidUntil  time.Time
	RevokedAt   *time.Time
	Scopes      Scopes
}

func (c *Capability) BucketKey() []byte {
	return c.Hash
}

func (c *Capability) Valid() bool {
	return c.RevokedAt == nil && time.Now().Before(c.ValidUntil)
}

func (c *Capability) Validate() error {
	return errors.Join(
		validate.NotEmpty("hash", c.Hash),
		validate.NotEmpty("scopes", c.Scopes),
	)
}

type CapabilityCtx struct {
	Hash   CapabilityHash
	User   User
	Scopes Scopes
}

func (c *CapabilityCtx) Requires(p Permission, res Resource) error {
	perm := c.Scopes.permissionFor(res)
	if perm == nil || p > *perm {
		return fmt.Errorf("requires %q scope: resource=%q capability=%q err=%w",
			p, res, c.Hash, ErrUnautorized)
	}

	return nil
}

func hash(id CapabilityID) CapabilityHash {
	if hash, ok := hashCash.Get(id); ok {
		return hash
	}

	hash := argon2.IDKey(id[:], []byte("j3ij?aSDi3jl1"),
		3, 64*1024, 4, 32)
	hashCash.Add(id, hash)

	return hash
}

func validUntil(validFor time.Duration) time.Time {
	return time.Now().Add(validFor)
}

func generateCapability(creator User, user User, scopes Scopes,
	validFor time.Duration) (CapabilityID, Capability, error) {
	rawID, err := uuid.NewRandom()
	if err != nil {
		return CapabilityID{}, Capability{},
			fmt.Errorf("generate capability: %w", err)
	}
	id := CapabilityID(rawID)

	capability := Capability{
		Hash:        hash(id),
		CreatedByID: creator.ID,
		UserID:      user.ID,
		ValidUntil:  validUntil(validFor),
		Scopes:      scopes,
	}

	// TODO: Use hmac on the ID
	return id, capability, nil
}

func set(ctx context.Context, user User,
	capability *Capability) (context.Context, error) {

	capCtx := CapabilityCtx{
		Hash:   capability.Hash,
		User:   user,
		Scopes: capability.Scopes,
	}
	return context.WithValue(ctx, AuthCtxKey, capCtx), nil
}

func Set(ctx context.Context, tx storage.ReadTx,
	capability *Capability) (context.Context, error) {
	user, err := storage.Load[*User](tx, userBucket, capability.UserID[:])
	if err != nil {
		return ctx, fmt.Errorf("set capability context: capability=%q err=%w",
			capability.Hash, err)
	}

	return set(ctx, *user, capability)
}

func FromContext(ctx context.Context) (CapabilityCtx, error) {
	value := ctx.Value(AuthCtxKey)
	if value == nil {
		return CapabilityCtx{}, ErrUnauthenticated
	}

	capability, ok := value.(CapabilityCtx)
	if !ok {
		return CapabilityCtx{}, fmt.Errorf("failed to cast '%v' to type CapabilityCtx: %w",
			value, ErrUnauthenticated)
	}

	return capability, nil
}

func IssueCapability(ctx context.Context, tx storage.WriteTx, user User, scopes Scopes,
	validFor time.Duration) (CapabilityID, *Capability, error) {
	cap, err := FromContext(ctx)
	if err != nil {
		err = fmt.Errorf("issue capability: err=%w", err)
		return CapabilityID{}, nil, err
	}

	// TODO: Can users widen their capabilities with that?
	if err := cap.Requires(PermissionWrite, userResource(user.ID)); err != nil {
		return CapabilityID{}, nil, err
	}

	id, capability, err := generateCapability(cap.User, user, scopes, validFor)
	if err != nil {
		return CapabilityID{}, nil, err
	}

	if err := storage.Store(tx, capabilityBucket, &capability, cap.User.ID); err != nil {
		return CapabilityID{}, nil, err
	}

	return id, &capability, nil
}

func findCapability(tx storage.ReadTx, hash CapabilityHash) (*Capability, error) {
	cap, err := storage.Load[*Capability](tx, capabilityBucket, hash)
	if err != nil {
		return nil, err
	}

	if !cap.Valid() {
		return nil, storage.ErrNotFound
	}

	return cap, nil
}

type shortCodeCapability struct {
	Code string
	Hash CapabilityHash
}

func (s shortCodeCapability) BucketKey() []byte {
	return []byte(s.Code)
}

func (s shortCodeCapability) Validate() error {
	return errors.Join(
		validate.NotEmpty("code", s.Code),
		validate.NotEmpty("hash", s.Hash),
	)
}

func storeWithShortCode(tx storage.WriteTx, code string,
	cap *Capability) error {
	// TODO: The code should also only be stored as hash.
	scc := shortCodeCapability{
		Code: code,
		Hash: cap.Hash,
	}
	if err := storage.Store(tx, shortCodeBucket, scc, cap.CreatedByID); err != nil {
		return fmt.Errorf("store short code: err=%w", err)
	}

	return nil
}

func IssueShortLivedCapability(ctx context.Context, tx storage.WriteTx, user User, scopes Scopes) (CapabilityID, string, *Capability, error) {
	id, cap, err := IssueCapability(ctx, tx, user, scopes, 5*time.Minute)
	if err != nil {
		return CapabilityID{}, "", nil, err
	}

	code := id.ShortCode()
	if err := storeWithShortCode(tx, code, cap); err != nil {
		return CapabilityID{}, "", nil, err
	}

	return id, code, cap, nil
}

func findCapabilityByShortCode(tx storage.ReadTx, code string) (*Capability, error) {
	mapping, err := storage.Load[shortCodeCapability](tx, shortCodeBucket, []byte(code))
	if err != nil {
		return nil, fmt.Errorf("find short code mapping: err=%w %w",
			err, ErrInvalidShortCode)
	}

	cap, err := storage.Load[*Capability](tx, capabilityBucket, mapping.Hash)
	if err != nil {
		return nil, fmt.Errorf("find by capability: err=%w %w",
			err, ErrInvalidShortCode)
	}

	if !cap.Valid() {
		return nil, fmt.Errorf("capability expired: err=%w",
			ErrInvalidShortCode)
	}

	return cap, nil
}

func RevokeCapability(tx storage.WriteTx, cap *Capability, user User) error {
	revokedAt := time.Now()
	cap.RevokedAt = &revokedAt

	if err := storage.Store(tx, capabilityBucket, cap, user.ID); err != nil {
		return fmt.Errorf("revoke capability: hash=%q, err=%w", cap.Hash, err)
	}

	return nil
}

func AsServiceUser(scopes Scopes, f func(ctx context.Context) error) error {
	cap := Capability{
		UserID: serviceUser.ID,
		Scopes: scopes,
	}

	ctx, err := set(context.Background(), serviceUser, &cap)
	if err != nil {
		return fmt.Errorf("as service user: err=%w", err)
	}

	return f(ctx)
}
