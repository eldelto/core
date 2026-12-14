package auth

import (
	"net/http"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
	"github.com/starfederation/datastar-go/datastar"
)

var (
	userTemplate = templater.GetP("user.html")
)

func NewUserController(service *Service) chi.Router {
	r := chi.NewRouter()
	r.Get("/me", errorHandlers.Handle(getMeHandler(service)))
	r.Get("/{id}", errorHandlers.Handle(getUserHandler(service)))
	r.Post("/{id}/logout", errorHandlers.Handle(logoutHandler(service)))

	return r
}

func getMeHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var user *User
		err := service.store.Read(func(tx storage.ReadTx) error {
			u, err := Me(r.Context(), tx)
			user = u
			return err
		})
		if err != nil {
			return err
		}

		http.Redirect(w, r, user.ID.String(), http.StatusSeeOther)
		return nil
	}
}

func getUserHandler(service *Service) web.Handler {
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

func logoutHandler(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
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

		sse := datastar.NewSSE(w, r)
		return sse.ExecuteScript("window.location.reload()")
	}
}
