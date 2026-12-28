package auth

import (
	"errors"
	"io"
	"net/http"
	"net/mail"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
)

var (
	magicLinkTemplate    = templater.GetP("magicLink.html")
	verificationTemplate = templater.GetP("verification.html")
)

func NewAuthController(service *Service) chi.Router {
	r := chi.NewRouter()
	r.Get("/login", errorHandlers.Handle(showLogin(service)))
	// TODO: Swap routes?
	r.Post("/login", errorHandlers.Handle(triggerLogin(service)))
	r.Post("/verify", errorHandlers.Handle(verify(service)))

	return r
}

func showLogin(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		_, cap, err := service.fromCookie(r)
		if err == nil {
			// TODO: Should this rather be handled by a middlware that
			// sets the capability context but not enforce it?
			err = service.store.Read(func(tx storage.ReadTx) error {
				ctx, err := Set(r.Context(), tx, cap)
				if err != nil {
					return err
				}

				r = r.Clone(ctx)
				return nil
			})
			if err == nil {
				return redirectAfterLogin(service, w, r, cap.UserID)
			}
		}

		return magicLinkTemplate.Execute(w, nil)
	}
}

type loginForm struct {
	Email web.Email
}

func triggerLogin(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var form loginForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		err := service.store.Write(func(tx storage.WriteTx) error {
			return service.sendMagicLink(r.Context(), tx, mail.Address(form.Email))
		})
		if err != nil {
			return err
		}

		return verificationTemplate.Execute(w, form.Email.Address)
	}
}

type verifyForm struct {
	Email web.Email
	Code  string
}

func redirectAfterLogin(service *Service, w http.ResponseWriter, r *http.Request,
	id storage.UserID) error {
	http.Redirect(w, r, service.LoginRedirect(r.Context()), http.StatusSeeOther)
	return nil
}

func verify(service *Service) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var form verifyForm
		if err := web.ParseForm(r, &form); err != nil {
			return err
		}

		var (
			capID CapabilityID
			cap   *Capability
			err   error
		)
		err = service.store.Write(func(tx storage.WriteTx) error {
			capID, cap, err = service.login(r.Context(), tx,
				mail.Address(form.Email), form.Code)
			return err
		})
		switch {
		case errors.Is(err, ErrInvalidShortCode):
			w.WriteHeader(http.StatusBadRequest)
			_, err := io.WriteString(w, "Invalid short code")
			return err
		case err != nil:
			return err
		}

		// TODO: Refactor to function?
		service.setCapabilityCookie(w, capID, *cap)
		err = service.store.Read(func(tx storage.ReadTx) error {
			ctx, err := Set(r.Context(), tx, cap)
			if err != nil {
				return err
			}

			r = r.Clone(ctx)
			return nil
		})
		if err != nil {
			return err
		}

		return redirectAfterLogin(service, w, r, cap.UserID)
	}
}
