package auth

import (
	"net/http"
	"net/mail"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
)

var (
	adminUsersTemplate = templater.GetP("adminUsers.html")
	adminUserTemplate  = templater.GetP("adminUser.html")
)

func NewAdminUserController(service *Service) chi.Router {
	r := chi.NewRouter()
	r.Route("/admin/user", func(r chi.Router) {
		r.Get("/", errorHandlers.Handle(adminListUsersHandler(service)))
		r.Post("/", errorHandlers.Handle(adminInviteUserHandler(service)))
		r.Get("/{id}", errorHandlers.Handle(adminGetUserHandler(service)))
		r.Put("/{id}", errorHandlers.Handle(adminUpdateUserHandler(service)))
		r.Delete("/{id}", errorHandlers.Handle(adminDeleteUserHandler(service)))
	})

	return r
}

type inviteForm struct {
	Email web.Email
}

type usersData struct {
	InviteForm inviteForm
	Users      []*User
}

func adminListUsersHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var users []*User
		err := service.store.Read(func(tx storage.ReadTx) error {
			u, err := ListUsers(r.Context(), tx)
			users = u
			return err
		})
		if err != nil {
			return err
		}

		data := usersData{
			Users: users,
		}
		return adminUsersTemplate.Execute(w, data)
	}
}

func adminInviteUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var form inviteForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		return service.store.Write(func(tx storage.WriteTx) error {
			return service.invite(r.Context(), tx, mail.Address(form.Email))
		})
	}
}

type userForm struct {
	Email web.Email
	Role  web.FormSelect
}

type updateUserData struct {
	User *User
	Form userForm
}

func adminGetUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := web.URLParamAsUUID(r, "id")
		if err != nil {
			return err
		}

		var user *User
		err = service.store.Read(func(tx storage.ReadTx) error {
			user, err = GetUser(r.Context(), tx, storage.UserID(userID))
			return err
		})
		if err != nil {
			return err
		}

		form := userForm{
			Email: web.Email(user.Email),
			Role: web.FormSelect{
				Value: user.Role.String(),
				Options: []string{
					RoleUser.String(),
					RoleAdmin.String(),
				},
			},
		}

		data := updateUserData{
			User: user,
			Form: form,
		}

		return adminUserTemplate.Execute(w, data)
	}
}

func adminUpdateUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.URLParamAsUUID(r, "id")
		if err != nil {
			return err
		}
		userID := storage.UserID(id)

		var form userForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		// TODO: Move to service
		return service.store.Write(func(tx storage.WriteTx) error {
			user, err := GetUser(r.Context(), tx, userID)
			if err != nil {
				return err
			}
			user.Email = mail.Address(form.Email)
			user.Role = ParseRole(form.Role.Value)

			return updateUser(r.Context(), tx, *user)
		})
	}
}

func adminDeleteUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.URLParamAsUUID(r, "id")
		if err != nil {
			return err
		}
		userID := storage.UserID(id)

		// TODO: Move to service
		return service.store.Write(func(tx storage.WriteTx) error {
			user, err := GetUser(r.Context(), tx, userID)
			if err != nil {
				return err
			}
			user.Status = StatusDeletionPending

			return updateUser(r.Context(), tx, *user)
		})
	}
}
