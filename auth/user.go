package auth

import (
	"context"
	"fmt"

	"github.com/eldelto/core/storage"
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
	cap, err := FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: err=%w", err)
	}

	if err := cap.Requires(PermissionRead, "/admin/user"); err != nil {
		return nil, err
	}

	users, err := storage.ListAll[*User](tx, userBucket)
	if err != nil {
		return nil, fmt.Errorf("list users: err=%w", err)
	}

	return users, nil
}

func Me(ctx context.Context, tx storage.ReadTx) (*User, error) {
	cap, err := FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("get user: err=%w", err)
	}

	return &cap.User, err
}

func GetUser(ctx context.Context, tx storage.ReadTx, id storage.UserID) (*User, error) {
	cap, err := FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("get user: err=%w", err)
	}

	if err := cap.Requires(PermissionRead, adminUserResource(id)); err != nil {
		return nil, err
	}

	user, err := storage.Load[*User](tx, userBucket, id[:])
	if err != nil {
		return nil, fmt.Errorf("get user: err=%w", err)
	}

	return user, nil
}

func updateUser(ctx context.Context, tx storage.WriteTx, data User) error {
	cap, err := FromContext(ctx)
	if err != nil {
		return fmt.Errorf("update user: err=%w", err)
	}

	if err := cap.Requires(PermissionWrite, adminUserResource(data.ID)); err != nil {
		return fmt.Errorf("update user: err=%w", err)
	}

	err = storage.Store[*User](tx, userBucket, &data, cap.User.ID)
	if err != nil {
		return fmt.Errorf("update user: err=%w", err)
	}

	return nil
}
