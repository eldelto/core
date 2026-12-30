package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"strconv"

	"github.com/eldelto/core/auth"
	"github.com/eldelto/core/internal/conf"
	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.etcd.io/bbolt"
)

const dbPath = "auth-service.db"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	port := conf.IntEnvVarWithDefault("PORT", 8080)
	rawHost := conf.EnvVarWithDefault("HOST",
		"http://localhost:"+strconv.Itoa(int(port)))

	host, err := url.Parse(rawHost)
	if err != nil {
		log.Fatal(err)
	}

	smtpUser := conf.EnvVarWithDefault("SMTP_USER", "")
	smtpPassword := conf.EnvVarWithDefault("SMTP_PASSWORD", "")
	smtpHost := conf.EnvVarWithDefault("SMTP_HOST", "localhost")
	smtpPort := conf.IntEnvVarWithDefault("SMTP_PORT", 587)

	adminUsers := conf.RequireEmailsEnvVar("AUTH_ADMIN_USERS")
	users := conf.EmailsEnvVar("AUTH_USERS")

	// Services
	bolt, err := bbolt.Open(dbPath, 0600, nil)
	if err != nil {
		log.Fatalf("failed to open bbolt DB %q: %v", dbPath, err)
	}
	store := storage.New(ctx, bolt)
	defer store.Close()

	mailer := web.NewMailer(host.String(), smtpHost, int(smtpPort),
		smtpUser, smtpPassword)

	defaultSender, err := mail.ParseAddress("no-reply@thy.computer")
	if err != nil {
		log.Fatal(err)
	}

	config := auth.Config{
		Host:          host,
		DefaultSender: defaultSender,
		LoginPath:     "/auth/login",
		LoginRedirect: func(cap auth.CapabilityCtx) *url.URL {
			if cap.User.Role == auth.RoleAdmin {
				u, err := url.Parse("/admin/user")
				if err != nil {
					panic(err)
				}
				return u
			}

			u, err := url.Parse("/user/me")
			if err != nil {
				panic(err)
			}
			return u
		},
		AdminUsers: adminUsers,
		Users:      users,
	}
	authService := auth.NewService(config, store, mailer,
		auth.InviteTemplate,
		auth.MagicLinkTemplate)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Compress(5))

	// Controllers
	r.Mount("/assets", web.NewAssetModule(auth.AssetsFS))
	r.Mount("/error", web.NewErrorController(auth.TemplatesFS, auth.AssetsFS))

	r.Mount("/auth", auth.NewAuthController(authService))
	r.With(authService.Middleware()).Mount("/user", auth.NewUserController(authService))
	r.With(authService.Middleware()).Mount("/", auth.NewAdminUserController(authService))

	http.Handle("/", r)

	log.Printf("Auth-Service listening on localhost:%d with host %q", port, host)
	log.Fatal(http.ListenAndServe(fmt.Sprintf(":%d", port), nil))
}
