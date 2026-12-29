package testutils

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
)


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
