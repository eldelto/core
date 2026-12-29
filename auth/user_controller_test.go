package auth

import (
	"net/http"
	"testing"

	. "github.com/eldelto/core/internal/testutils"
	"github.com/eldelto/core/storage"
)

func TestLogout(t *testing.T) {
	client, service, mailer := setupControllerTest(t)

	email := "test@thy.computer"
	var user *User
	service.store.Write(func(tx storage.WriteTx) error {
		user = createUserAsAdmin(t, tx, email)
		return nil
	})

	// Verify page
	data := map[string][]string{
		"loginForm.Email": {email},
	}
	res := client.POST("/auth/login", data)
	AssertEquals(t, http.StatusOK, res.Status, "verify page status")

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

	// Current user
	res = client.GET("/user/me")
	AssertEquals(t, http.StatusOK, res.Status, "me status")
	AssertStringContains(t, "Welcome "+email, res.Content, "me content")

	// Logout
	res = client.POST("/user/"+user.ID.String()+"/logout", nil)
	AssertEquals(t, http.StatusOK, res.Status, "logout status")

	// Current user again
	res = client.GET("/user/me")
	AssertEquals(t, http.StatusOK, res.Status, "me status after logout")
	AssertStringContains(t, `id="loginForm.Email"`, res.Content,
		"login form E-mail input after logout")

	cookie = client.Cookie("thy_session")
	AssertNil(t, cookie, "session cookie after logout")
}
