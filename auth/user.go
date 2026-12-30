package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"

	"github.com/eldelto/core/storage"
	"github.com/google/uuid"
)

func userResource(id storage.UserID, parts ...string) Resource {
	parts = append([]string{"/user", id.String()}, parts...)
	return NewResource(parts...)
}

func adminUserResource(id storage.UserID, parts ...string) Resource {
	parts = append([]string{"/admin/user", id.String()}, parts...)
	return NewResource(parts...)
}

func ListUsers(ctx context.Context, tx storage.ReadTx) ([]*User, error) {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionRead, "/admin/user"); err != nil {
		return nil, err
	}

	users, err := storage.ListAll[*User](tx, userBucket)
	if err != nil {
		return nil, fmt.Errorf("list users: err=%w", err)
	}

	return users, nil
}

func Me(ctx context.Context, tx storage.ReadTx) *User {
	cap := FromContext(ctx)
	return &cap.User
}

func GetUser(ctx context.Context, tx storage.ReadTx, id storage.UserID) (*User, error) {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionRead, adminUserResource(id)); err != nil {
		return nil, err
	}

	user, err := storage.Load[*User](tx, userBucket, id[:])
	if err != nil {
		return nil, fmt.Errorf("get user: err=%w", err)
	}

	return user, nil
}

func findUserByEmail(ctx context.Context, tx storage.ReadTx, email mail.Address) (*User, error) {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionRead, userEmailResource(email)); err != nil {
		return nil, err
	}

	return storage.LoadFunc[*User](tx, userBucket, func(u *User) bool {
		return u.Email.Address == email.Address && !u.Deleted()
	})
}

func createUser(ctx context.Context, tx storage.WriteTx,
	email mail.Address) (*User, error) {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionWrite, "/admin/user"); err != nil {
		return nil, err
	}

	user, err := findUserByEmail(ctx, tx, email)
	switch {
	case err == nil:
		return user, nil
	case !errors.Is(err, storage.ErrNotFound):
		return nil, err
	}

	id, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("create user ID: err=%w", err)
	}

	user = &User{
		ID:    storage.UserID(id),
		Email: email,
		Role:  RoleUser,
	}

	if err := storage.Store(tx, userBucket, user, cap.User.ID); err != nil {
		return nil, fmt.Errorf("create user: err=%w", err)
	}

	return user, nil
}

func updateUser(ctx context.Context, tx storage.WriteTx, user *User) error {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionWrite, adminUserResource(user.ID)); err != nil {
		return fmt.Errorf("update user: err=%w", err)
	}

	err := storage.Store[*User](tx, userBucket, user, cap.User.ID)
	if err != nil {
		return fmt.Errorf("update user: err=%w", err)
	}

	return nil
}

func provisionUser(ctx context.Context, tx storage.WriteTx, email mail.Address,
	role Role) (*User, error) {
	u, err := createUser(ctx, tx, email)
	if err != nil {
		return nil, fmt.Errorf("provision user: %w", err)
	}

	u.Role = role
	if err := updateUser(ctx, tx, u); err != nil {
		return nil, fmt.Errorf("provision user: %w", err)
	}

	return u, nil
}

func deleteUser(ctx context.Context, tx storage.WriteTx, user *User) error {
	cap := FromContext(ctx)
	if err := cap.Requires(PermissionWrite, adminUserResource(user.ID)); err != nil {
		return fmt.Errorf("delete user: err=%w", err)
	}

	user.Role = RoleUser
	user.Status = StatusDeletionPending
	err := storage.Store[*User](tx, userBucket, user, cap.User.ID)
	if err != nil {
		return fmt.Errorf("delete user: err=%w", err)
	}

	return nil
}
