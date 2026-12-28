package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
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
	path := filepath.Join(os.TempDir(), "db")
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

type HttpClient struct {
	server *httptest.Server
	client *http.Client
}

func NewHttpClient(t *testing.T, h http.Handler) *HttpClient {
	s := httptest.NewTestServer(t, h)
	c := s.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		panic(err)
	}
	c.Jar = jar

	return &HttpClient{
		server: s,
		client: c,
	}
}

func (c *HttpClient) Close() {
	c.server.Close()
}

func (c *HttpClient) Cookie(key string) *http.Cookie {
	url, err := url.Parse(c.server.URL)
	if err != nil {
		panic(err)
	}

	cookies := c.client.Jar.Cookies(url)
	for _, c := range cookies {
		if c.Name == key {
			return c
		}
	}

	return nil
}

type HttpResponse struct {
	Status  int
	Content string
}

func (c *HttpClient) GET(path string) HttpResponse {
	url, err := url.JoinPath(c.server.URL, path)
	if err != nil {
		panic(err)
	}

	res, err := c.client.Get(url)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()

	content, err := io.ReadAll(res.Body)
	if err != nil {
		panic(err)
	}

	return HttpResponse{
		Status:  res.StatusCode,
		Content: string(content),
	}
}

func (c *HttpClient) POST(path string, data url.Values) HttpResponse {
	url, err := url.JoinPath(c.server.URL, path)
	if err != nil {
		panic(err)
	}

	res, err := c.client.PostForm(url, data)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()

	content, err := io.ReadAll(res.Body)
	if err != nil {
		panic(err)
	}

	return HttpResponse{
		Status:  res.StatusCode,
		Content: string(content),
	}
}

func createUserAsAdmin(t *testing.T, tx storage.WriteTx, rawEmail string) {
	t.Helper()

	email, err := mail.ParseAddress(rawEmail)
	if err != nil {
		panic(err)
	}

	scopes := Scopes{}
	scopes.Add(PermissionWrite, "/admin/user")

	err = AsServiceUser(scopes, func(ctx context.Context) error {
		_, err := createUser(ctx, tx, *email)
		return err
	})
	AssertNoError(t, err, "create user")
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

	r := regexp.MustCompile(`<h2>([^<>]+)</h2>`)
	matches := r.FindStringSubmatch(mails[0].Content)
	AssertEquals(t, 2, len(matches), "E-mail short code")
	code := matches[1]

	data = map[string][]string{
		"verifyForm.Email": {email},
		"verifyForm.Code":  {code},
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

	r := regexp.MustCompile(`<h2>([^<>]+)</h2>`)
	matches := r.FindStringSubmatch(mails[0].Content)
	AssertEquals(t, 2, len(matches), "E-mail short code")
	code := matches[1]

	data = map[string][]string{
		"verifyForm.Email": {"wrong@thy.computer"},
		"verifyForm.Code":  {code},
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
