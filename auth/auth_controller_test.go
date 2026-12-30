package auth

import (
	"context"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	. "github.com/eldelto/core/internal/testutils"

	"github.com/eldelto/core/storage"
	"github.com/eldelto/core/web"
	"github.com/go-chi/chi/v5"
)

func setupControllerTest(t *testing.T) (*HttpClient, *Service, *web.StubMailer) {
	path := filepath.Join(os.TempDir(), "auth-test.db")
	store := storage.Require(t.Context(), path)
	t.Cleanup(func() { store.Close() })

	mailer := &web.StubMailer{}
	defaultSender, err := mail.ParseAddress("no-reply@thy.computer")
	if err != nil {
		t.Fatal(err)
	}

	host, err := url.Parse("http://localhost:9999")
	if err != nil {
		t.Fatal(err)
	}

	config := Config{
		Host:          host,
		DefaultSender: defaultSender,
	}
	service := NewService(config, store, mailer, InviteTemplate, MagicLinkTemplate)

	r := chi.NewRouter()

	// Controllers
	r.Mount("/assets", web.NewAssetModule(AssetsFS))

	r.Mount("/auth", NewAuthController(service))
	r.With(service.Middleware()).Mount("/user", NewUserController(service))

	client := NewHttpClient(t, r)
	t.Cleanup(func() { client.Close() })

	return client, service, mailer
}

func createUserAsAdmin(t TI, tx storage.WriteTx, rawEmail string) *User {
	t.Helper()

	email, err := mail.ParseAddress(rawEmail)
	if err != nil {
		panic(err)
	}

	scopes := Scopes{}
	scopes.Add(PermissionWrite, "/admin/user")
	scopes.Add(PermissionWrite, "/user/*")

	var user *User
	err = AsServiceUser(scopes, func(ctx context.Context) error {
		u, err := createUser(ctx, tx, *email)
		user = u
		return err
	})
	AssertNoError(t, err, "create user")

	return user
}

var emailCodeRegex = regexp.MustCompile(`<h2>([^<>]+)</h2>`)

func extractCodeFromEmail(content string) *string {
	matches := emailCodeRegex.FindStringSubmatch(content)
	if len(matches) != 2 {
		return nil
	}

	return &matches[1]
}

func TestLoginFlow_Success(t *testing.T) {
	client, service, mailer := setupControllerTest(t)

	email := "test@thy.computer"

	service.store.Write(func(tx storage.WriteTx) error {
		createUserAsAdmin(t, tx, email)
		return nil
	})

	// Login page
	res := client.GET("/auth/login")
	AssertEquals(t, http.StatusOK, res.Status, "login page status")
	AssertStringContains(t, `id="loginForm.Email"`, res.Content,
		"login form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"login form login button")

	// Verify page
	data := map[string][]string{
		"loginForm.Email": {email},
	}
	res = client.POST("/auth/login", data)
	AssertEquals(t, http.StatusOK, res.Status, "verify page status")
	AssertStringContains(t, `id="verifyForm.Code"`, res.Content,
		"verify form code input")
	AssertStringContains(t, `id="verifyForm.Email"`, res.Content,
		"verify form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"verify form login button")

	mails := mailer.SentMails
	AssertEquals(t, 1, len(mails), "E-mail count during login")

	code := extractCodeFromEmail(mails[0].Content)
	AssertNotNil(t, code, "E-mail short code")

	data = map[string][]string{
		"verifyForm.Email": {email},
		"verifyForm.Code":  {*code},
	}

	res = client.POST("/auth/verify", data)
	AssertEquals(t, http.StatusOK, res.Status, "verification status")
	AssertStringContains(t, "Welcome "+email, res.Content, "user page redirect")

	cookie := client.Cookie("thy_session")
	AssertNotNil(t, cookie, "session cookie")

	// Users get redirected from the login page if they are already logged in.
	res = client.GET("/auth/login")
	AssertEquals(t, http.StatusOK, res.Status, "login redirect status")
	AssertStringContains(t, "Welcome "+email, res.Content, "login redirect")
}

func TestLoginFlow_UnknownUser(t *testing.T) {
	client, _, mailer := setupControllerTest(t)

	email := "unknown@thy.computer"

	// Login page
	res := client.GET("/auth/login")
	AssertEquals(t, http.StatusOK, res.Status, "login page status")
	AssertStringContains(t, `id="loginForm.Email"`, res.Content,
		"login form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"login form login button")

	// Verify page
	data := map[string][]string{
		"loginForm.Email": {email},
	}
	res = client.POST("/auth/login", data)
	AssertEquals(t, http.StatusOK, res.Status, "verify page status")
	AssertStringContains(t, `id="verifyForm.Code"`, res.Content,
		"verify form code input")
	AssertStringContains(t, `id="verifyForm.Email"`, res.Content,
		"verify form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"verify form login button")

	mails := mailer.SentMails
	AssertEquals(t, 0, len(mails), "E-mail count during login")
}

func TestLoginFlow_WrongCode(t *testing.T) {
	client, service, _ := setupControllerTest(t)

	email := "test@thy.computer"

	service.store.Write(func(tx storage.WriteTx) error {
		createUserAsAdmin(t, tx, email)
		return nil
	})

	// Login page
	res := client.GET("/auth/login")
	AssertEquals(t, http.StatusOK, res.Status, "login page status")
	AssertStringContains(t, `id="loginForm.Email"`, res.Content,
		"login form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"login form login button")

	// Verify page
	data := map[string][]string{
		"loginForm.Email": {email},
	}
	res = client.POST("/auth/login", data)
	AssertEquals(t, http.StatusOK, res.Status, "verify page status")
	AssertStringContains(t, `id="verifyForm.Code"`, res.Content,
		"verify form code input")
	AssertStringContains(t, `id="verifyForm.Email"`, res.Content,
		"verify form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"verify form login button")

	data = map[string][]string{
		"verifyForm.Email": {email},
		"verifyForm.Code":  {"wrong"},
	}

	res = client.POST("/auth/verify", data)
	AssertEquals(t, http.StatusBadRequest, res.Status, "verification status")

	cookie := client.Cookie("thy_session")
	AssertNil(t, cookie, "session cookie")
}

func TestLoginFlow_WrongEmail(t *testing.T) {
	client, service, mailer := setupControllerTest(t)

	email := "test@thy.computer"

	service.store.Write(func(tx storage.WriteTx) error {
		createUserAsAdmin(t, tx, email)
		return nil
	})

	// Login page
	res := client.GET("/auth/login")
	AssertEquals(t, http.StatusOK, res.Status, "login page status")
	AssertStringContains(t, `id="loginForm.Email"`, res.Content,
		"login form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"login form login button")

	// Verify page
	data := map[string][]string{
		"loginForm.Email": {email},
	}
	res = client.POST("/auth/login", data)
	AssertEquals(t, http.StatusOK, res.Status, "verify page status")
	AssertStringContains(t, `id="verifyForm.Code"`, res.Content,
		"verify form code input")
	AssertStringContains(t, `id="verifyForm.Email"`, res.Content,
		"verify form E-mail input")
	AssertStringContains(t, `<button class="primary">Login</button>`, res.Content,
		"verify form login button")

	mails := mailer.SentMails
	AssertEquals(t, 1, len(mails), "E-mail count during login")

	code := extractCodeFromEmail(mails[0].Content)
	AssertNotNil(t, code, "E-mail short code")

	data = map[string][]string{
		"verifyForm.Email": {"wrong@thy.computer"},
		"verifyForm.Code":  {*code},
	}

	res = client.POST("/auth/verify", data)
	AssertNotEquals(t, http.StatusOK, res.Status, "verification status")

	cookie := client.Cookie("thy_session")
	AssertNil(t, cookie, "session cookie")
}

// TODO:
// - Admin redirect to /admin/user?
// - Provision users via env setting
// - Logout
