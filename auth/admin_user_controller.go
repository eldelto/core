package auth

import (
	"net/http"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
)

var (
	adminUsersTemplate = templater.GetP("adminUsers.html")
	// adminUserTemplate  = templater.GetP("adminUser.html")
)

func NewAdminUserController(service *Service) chi.Router {
	r := chi.NewRouter()
	r.Get("/", errorHandlers.Handle(adminListUsersHandler(service)))
	r.Get("/{id}", errorHandlers.Handle(adminGetUserHandler(service)))
	r.Put("/{id}", errorHandlers.Handle(adminUpdateUserHandler(service)))
	r.Delete("/{id}", errorHandlers.Handle(adminDeleteUserHandler(service)))

	return r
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

		return adminUsersTemplate.Execute(w, users)
	}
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

		return userTemplate.Execute(w, user)
	}
}

func adminUpdateUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.URLParamAsUUID(r, "id")
		if err != nil {
			return err
		}
		userID := storage.UserID(id)

		user := User{ID: userID}
		// TODO:
		// if err := web.ParseFromForm(r, &user); err != nil {
		// 	return err
		// }

		err = service.store.Write(func(tx storage.WriteTx) error {
			return UpdateUser(r.Context(), tx, user)
		})
		if err != nil {
			return err
		}

		http.Redirect(w, r, "user/"+userID.String(), http.StatusSeeOther)
		return nil
	}
}

func adminDeleteUserHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		// TODO: Implement

		userID, err := web.URLParamAsUUID(r, "id")
		if err != nil {
			return err
		}

		err = service.store.Write(func(tx storage.WriteTx) error {
			return service.logout(r.Context(), tx, storage.UserID(userID))
		})
		if err != nil {
			return err
		}

		return nil
	}
}
