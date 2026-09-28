package common4all

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/auth/token4auth"
	"github.com/strongo/i18n"
	"github.com/strongo/strongoapp"
)

type errResponseWriter struct {
	header http.Header
	status int
}

func (e *errResponseWriter) Header() http.Header {
	if e.header == nil {
		e.header = make(http.Header)
	}
	return e.header
}

func (e *errResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("simulated write error")
}

func (e *errResponseWriter) WriteHeader(statusCode int) {
	e.status = statusCode
}

func TestApiCommonBranches(t *testing.T) {
	ctx := context.Background()

	// 1. GetStrID
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for empty idParamName")
			}
		}()
		GetStrID(ctx, httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), "")
	}()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/?id=123", nil)
	if id := GetStrID(ctx, rec, req, "missing"); id != "" {
		t.Errorf("expected empty string for missing param, got %q", id)
	}
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing param, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	if id := GetStrID(ctx, rec, req, "id"); id != "123" {
		t.Errorf("expected '123', got %q", id)
	}

	// 2. HasError
	rec = httptest.NewRecorder()
	if HasError(ctx, rec, nil, "User", "1", 0) {
		t.Error("expected false for nil error")
	}

	// record.IsNotFound(err) with notFoundStatus == 0
	rec = httptest.NewRecorder()
	if !HasError(ctx, rec, dalrecord.ErrRecordNotFound, "User", "1", 0) {
		t.Error("expected true for not found error")
	}
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}

	// record.IsNotFound(err) with notFoundStatus != 0
	rec = httptest.NewRecorder()
	if !HasError(ctx, rec, dalrecord.ErrRecordNotFound, "User", "1", http.StatusGone) {
		t.Error("expected true for not found error")
	}
	if rec.Code != http.StatusGone {
		t.Errorf("expected 410, got %d", rec.Code)
	}

	// other error
	rec = httptest.NewRecorder()
	if !HasError(ctx, rec, errors.New("db error"), "User", "1", 0) {
		t.Error("expected true for db error")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}

	// 3. JsonToResponse with marshal error
	rec = httptest.NewRecorder()
	JsonToResponse(ctx, rec, make(chan int))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500 on marshal error, got %d", rec.Code)
	}

	// JsonToResponse with writer error
	errWriter := &errResponseWriter{}
	JsonToResponse(ctx, errWriter, map[string]string{"k": "v"})
	if errWriter.status != http.StatusInternalServerError {
		t.Errorf("expected 500 on write error, got %d", errWriter.status)
	}

	// 4. ErrorAsJson
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for status == 0")
			}
		}()
		ErrorAsJson(ctx, httptest.NewRecorder(), 0, errors.New("err"))
	}()

	rec = httptest.NewRecorder()
	ErrorAsJson(ctx, rec, http.StatusInternalServerError, errors.New("server error"))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	ErrorAsJson(ctx, rec, http.StatusBadRequest, errors.New("bad request"))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestClientInfo(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	req.RemoteAddr = "1.2.3.4:5678"

	ci := NewClientInfoFromRequest(req)
	if ci.UserAgent != "TestAgent/1.0" || ci.RemoteAddr != "1.2.3.4:5678" {
		t.Errorf("unexpected ClientInfo: %+v", ci)
	}
}

func TestDeeplinker(t *testing.T) {
	// AppHashPathToReceipt
	if p := Deeplink.AppHashPathToReceipt("r1"); p != "receipt=r1" {
		t.Errorf("unexpected receipt path: %q", p)
	}

	// hosts
	if h := host("prod"); h != "debtus.app" {
		t.Errorf("expected debtus.app, got %q", h)
	}
	if h := host(strongoapp.LocalHostEnv); h != "local.debtus.app" {
		t.Errorf("expected local.debtus.app, got %q", h)
	}
	if h := host("dev"); h != "dev1.debtus.app" {
		t.Errorf("expected dev1.debtus.app, got %q", h)
	}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for unknown environment")
			}
		}()
		host("unknown")
	}()

	// Linker methods
	linker := NewLinker("prod", "user1", "en", "iss")
	contactURL := linker.UrlToContact("c1")
	if !strings.Contains(contactURL, "/contact?id=c1") || !strings.Contains(contactURL, "lang=en") {
		t.Errorf("unexpected contact URL: %q", contactURL)
	}

	mainURL := linker.ToMainScreen()
	if !strings.Contains(mainURL, "/app/#") {
		t.Errorf("unexpected main URL: %q", mainURL)
	}
}

type mockTx struct {
	dal.ReadwriteTransaction
	insertFunc func(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error
	setFunc    func(ctx context.Context, record dalrecord.Record) error
	getFunc    func(ctx context.Context, record dalrecord.Record) error
}

func (m mockTx) Insert(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
	if m.insertFunc != nil {
		return m.insertFunc(ctx, record, options...)
	}
	return nil
}

func (m mockTx) Set(ctx context.Context, record dalrecord.Record) error {
	if m.setFunc != nil {
		return m.setFunc(ctx, record)
	}
	return nil
}

func (m mockTx) Get(ctx context.Context, record dalrecord.Record) error {
	if m.getFunc != nil {
		return m.getFunc(ctx, record)
	}
	return nil
}

func TestEmailDal(t *testing.T) {
	ctx := context.Background()
	dalInstance := NewEmailDal()

	// 1. InsertEmail tx failure
	txFail := mockTx{
		insertFunc: func(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
			return errors.New("insert failed")
		},
	}
	_, err := dalInstance.InsertEmail(ctx, txFail, &models4auth.EmailData{})
	if err == nil {
		t.Error("expected error on insert failure")
	}

	// 2. InsertEmail generatedEmailID failure (key is nil or invalid)
	txBadKey := mockTx{
		insertFunc: func(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
			k := dalrecord.NewKeyWithID(models4auth.EmailKind, 123)
			*record.Key() = *k
			return nil
		},
	}
	if _, err := dalInstance.InsertEmail(ctx, txBadKey, &models4auth.EmailData{}); err == nil {
		t.Error("expected error when adapter generated invalid key ID")
	}

	// Record key is initialized with nil id, but key itself is not nil.
	// Test generatedEmailID directly with nil key:
	if _, err := generatedEmailID(nil); err == nil {
		t.Error("expected error for nil key")
	}
	// generatedEmailID with empty string ID:
	emptyKey := dalrecord.NewKeyWithID(models4auth.EmailKind, "")
	if _, err := generatedEmailID(emptyKey); err == nil {
		t.Error("expected error for empty string ID")
	}

	// 3. InsertEmail success
	txSuccess := mockTx{
		insertFunc: func(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
			// Adapter sets ID on record
			k := dalrecord.NewKeyWithID(models4auth.EmailKind, "generated-email-id")
			record.SetError(nil)
			// set key:
			*record.Key() = *k
			return nil
		},
	}
	email, err := dalInstance.InsertEmail(ctx, txSuccess, &models4auth.EmailData{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if email.ID != "generated-email-id" {
		t.Errorf("expected 'generated-email-id', got %q", email.ID)
	}

	// 4. UpdateEmail
	var setCalled bool
	txSet := mockTx{
		setFunc: func(ctx context.Context, record dalrecord.Record) error {
			setCalled = true
			return nil
		},
	}
	if err := dalInstance.UpdateEmail(ctx, txSet, email); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !setCalled {
		t.Error("expected Set to be called")
	}

	// 5. GetEmailByID
	var getCalled bool
	txGet := mockTx{
		getFunc: func(ctx context.Context, record dalrecord.Record) error {
			getCalled = true
			return nil
		},
	}
	if _, err := dalInstance.GetEmailByID(ctx, txGet, "e1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !getCalled {
		t.Error("expected Get to be called")
	}
}

func TestGetUserID(t *testing.T) {
	ctx := context.Background()

	// 1. Default without ?user=
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/path", nil)
	uid := GetUserID(ctx, rec, req, token4auth.AuthInfo{UserID: "u1"})
	if uid != "u1" {
		t.Errorf("expected 'u1', got %q", uid)
	}

	// 2. Query param ?user=u1 (same user)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/path?user=u1", nil)
	uid = GetUserID(ctx, rec, req, token4auth.AuthInfo{UserID: "u1"})
	if uid != "u1" {
		t.Errorf("expected 'u1', got %q", uid)
	}

	// 3. Query param ?user=u2 (different user, not admin) -> 403 Forbidden
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/path?user=u2", nil)
	uid = GetUserID(ctx, rec, req, token4auth.AuthInfo{UserID: "u1", IsAdmin: false})
	if uid != "" {
		t.Errorf("expected empty string on forbidden, got %q", uid)
	}
	if rec.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rec.Code)
	}

	// 4. Query param ?user=u2 (different user, is admin) -> allowed
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/path?user=u2", nil)
	uid = GetUserID(ctx, rec, req, token4auth.AuthInfo{UserID: "u1", IsAdmin: true})
	if uid != "u2" {
		t.Errorf("expected 'u2', got %q", uid)
	}
}

func TestOptionsHandler(t *testing.T) {
	ctx := context.Background()

	// 1. Method != OPTIONS panics
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for Method != OPTIONS")
			}
		}()
		OptionsHandler(ctx, httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}()

	// 2. Missing Origin header
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodOptions, "/", nil)
	OptionsHandler(ctx, rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing origin, got %d", rec.Code)
	}

	// 3. Unknown origin not matching port 8100
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "https://malicious.com")
	OptionsHandler(ctx, rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for bad origin, got %d", rec.Code)
	}

	// 4. Unsupported requested method (e.g. DELETE)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "https://sneat.app")
	req.Header.Set("Access-Control-Request-Method", "DELETE")
	OptionsHandler(ctx, rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for unsupported method, got %d", rec.Code)
	}

	// 5. Valid origin with GET and Request-Headers
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "https://sneat.app")
	req.Header.Set("Access-Control-Request-Method", "GET")
	req.Header.Set("Access-Control-Request-Headers", "X-Custom, Authorization")
	OptionsHandler(ctx, rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://sneat.app" {
		t.Errorf("unexpected allow-origin: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec.Header().Get("Access-Control-Allow-Methods") != "GET" {
		t.Errorf("unexpected allow-methods: %q", rec.Header().Get("Access-Control-Allow-Methods"))
	}
	if rec.Header().Get("Access-Control-Allow-Headers") != "X-Custom, Authorization" {
		t.Errorf("unexpected allow-headers: %q", rec.Header().Get("Access-Control-Allow-Headers"))
	}

	// 6. Valid origin with POST and port 8100 and empty Request-Headers
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodOptions, "/", nil)
	req.Header.Set("Origin", "http://mydev:8100")
	req.Header.Set("Access-Control-Request-Method", "POST")
	OptionsHandler(ctx, rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://mydev:8100" {
		t.Errorf("unexpected allow-origin: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec.Header().Get("Access-Control-Allow-Methods") != "POST" {
		t.Errorf("unexpected allow-methods: %q", rec.Header().Get("Access-Control-Allow-Methods"))
	}

	// 7. Other valid predefined origins
	for _, origin := range []string{"http://localhost:8080", "http://localhost:8100", "https://local-app.sneat.ws"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodOptions, "/", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "GET")
		OptionsHandler(ctx, rec, req)
		if rec.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Errorf("expected %q, got %q", origin, rec.Header().Get("Access-Control-Allow-Origin"))
		}
	}
}

func TestLocales(t *testing.T) {
	// panic on invalid len
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for len != 2")
			}
		}()
		Locale2to5("e")
	}()

	if loc := Locale2to5("en"); loc != i18n.LocaleCodeEnUS {
		t.Errorf("expected %q, got %q", i18n.LocaleCodeEnUS, loc)
	}
	if loc := Locale2to5("EN"); loc != i18n.LocaleCodeEnUS {
		t.Errorf("expected %q, got %q", i18n.LocaleCodeEnUS, loc)
	}
	if loc := Locale2to5("fr"); loc != "fr-FR" {
		t.Errorf("expected 'fr-FR', got %q", loc)
	}
}

type mockTranslator struct {
	localeCode   string
	translations map[string]string
}

func (m mockTranslator) Locale() i18n.Locale {
	return i18n.Locale{Code5: m.localeCode}
}

func (m mockTranslator) Translate(key string, _ ...any) string {
	return m.translations[key]
}

func (m mockTranslator) TranslateWithMap(key string, _ map[string]string) string {
	return m.translations[key]
}

func (m mockTranslator) TranslateNoWarning(key string, _ ...any) string {
	return m.translations[key]
}

func TestTemplatesByLocale(t *testing.T) {
	ctx := context.Background()

	// TextTemplates
	textProvider := NewTextTemplates()

	// 1. Text parse error
	trErr := mockTranslator{
		localeCode:   "en-US",
		translations: map[string]string{"bad": "{{.Missing unclosed"},
	}
	if _, err := textProvider.RenderTemplate(ctx, trErr, "bad", nil); err == nil {
		t.Error("expected error on bad template syntax")
	}

	// 2. Text execute error
	trExecErr := mockTranslator{
		localeCode:   "en-US",
		translations: map[string]string{"execErr": "{{call .}}"},
	}
	if _, err := textProvider.RenderTemplate(ctx, trExecErr, "execErr", 42); err == nil {
		t.Error("expected error on template execute failure")
	}

	// 3. Text success compile, cache, and reuse
	trOK := mockTranslator{
		localeCode:   "en-US",
		translations: map[string]string{"greeting": "Hello, {{.Name}}!"},
	}
	out1, err := textProvider.RenderTemplate(ctx, trOK, "greeting", map[string]string{"Name": "World"})
	if err != nil || out1 != "Hello, World!" {
		t.Fatalf("first render failed: %q, err=%v", out1, err)
	}
	out2, err := textProvider.RenderTemplate(ctx, trOK, "greeting", map[string]string{"Name": "Sneat"})
	if err != nil || out2 != "Hello, Sneat!" {
		t.Fatalf("second render (cached) failed: %q, err=%v", out2, err)
	}

	// HtmlTemplates
	htmlProvider := NewHtmlTemplates()

	// 1. Html parse error
	var buf bytes.Buffer
	if err := htmlProvider.RenderTemplate(ctx, &buf, trErr, "bad", nil); err == nil {
		t.Error("expected error on bad html template syntax")
	}

	// 2. Html execute error
	buf.Reset()
	if err := htmlProvider.RenderTemplate(ctx, &buf, trExecErr, "execErr", 42); err == nil {
		t.Error("expected error on html template execute failure")
	}

	// 3. Html success compile, cache, and reuse
	buf.Reset()
	if err := htmlProvider.RenderTemplate(ctx, &buf, trOK, "greeting", map[string]string{"Name": "World"}); err != nil {
		t.Fatalf("first html render failed: %v", err)
	}
	if buf.String() != "Hello, World!" {
		t.Errorf("unexpected html output: %q", buf.String())
	}
	buf.Reset()
	if err := htmlProvider.RenderTemplate(ctx, &buf, trOK, "greeting", map[string]string{"Name": "Sneat"}); err != nil {
		t.Fatalf("second html render (cached) failed: %v", err)
	}
	if buf.String() != "Hello, Sneat!" {
		t.Errorf("unexpected html output: %q", buf.String())
	}
}

func TestUtilsEncodeDecode(t *testing.T) {
	// EncodeID & DecodeID
	encoded := EncodeID(123456789)
	decoded, err := DecodeID(encoded)
	if err != nil || decoded != 123456789 {
		t.Fatalf("failed DecodeID: got %d, err %v", decoded, err)
	}

	if _, err := DecodeID(""); !errors.Is(err, ErrEmptyID) {
		t.Errorf("expected ErrEmptyID, got %v", err)
	}

	if _, err := DecodeID("invalid!base64!"); err == nil {
		t.Error("expected error for invalid base64 in DecodeID")
	}

	// EncodeIntID & DecodeIntID
	encodedInt := EncodeIntID(4242)
	decodedInt, err := DecodeIntID(encodedInt)
	if err != nil || decodedInt != 4242 {
		t.Fatalf("failed DecodeIntID: got %d, err %v", decodedInt, err)
	}

	if _, err := DecodeIntID(""); !errors.Is(err, ErrEmptyID) {
		t.Errorf("expected ErrEmptyID, got %v", err)
	}

	if _, err := DecodeIntID("invalid!base64!"); err == nil {
		t.Error("expected error for invalid base64 in DecodeIntID")
	}
}
