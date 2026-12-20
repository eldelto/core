package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	_ "net/http/pprof"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"strconv"

	"github.com/eldelto/core/auth"
	"github.com/eldelto/core/internal/conf"
	"github.com/eldelto/core/internal/moneypenny"
	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.etcd.io/bbolt"
)

const dbPath = "money-penny.db"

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

	// Services
	bolt, err := bbolt.Open(dbPath, 0600, nil)
	if err != nil {
		log.Fatalf("failed to open bbolt DB %q: %v", dbPath, err)
	}
	store := storage.New(ctx, bolt)
	defer store.Close()

	mailer := web.NewMailer(host.String(), smtpHost, int(smtpPort),
		smtpUser, smtpPassword)

	defaultSender, err := mail.ParseAddress("no-reply@eldelto.net")
	if err != nil {
		log.Fatal(err)
	}

	config := auth.Config{
		Host:          host,
		DefaultSender: defaultSender,
		LoginPath:     "/auth/login",
		LoginRedirect: func(cap auth.CapabilityCtx) *url.URL {
			u, err := url.Parse("/user/" + cap.User.ID.String() + "/billingPeriod/current")
			if err != nil {
				panic(err)
			}
			return u
		},
	}
	authService := auth.NewService(config, store, mailer,
		auth.InviteTemplate, auth.MagicLinkTemplate)

	moneypenny.Initialize(store)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Compress(5))

	// Controllers
	r.Mount("/assets", web.NewAssetModule(moneypenny.AssetsFS))

	r.Mount("/auth", auth.NewAuthController(authService))
	r.With(authService.Middleware()).Mount("/user", auth.NewUserController(authService))
	r.With(authService.Middleware()).
		Mount("/user/{userID}/category", moneypenny.NewCategoryController(store))
	r.With(authService.Middleware()).
		Mount("/user/{userID}/billingPeriod", moneypenny.NewBillingPeriodController(store))

	http.Handle("/", r)

	log.Printf("Money-Penny listening on localhost:%d with host %q", port, host)
	log.Fatal(http.ListenAndServe(fmt.Sprintf(":%d", port), nil))
}
