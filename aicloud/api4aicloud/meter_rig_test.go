// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/logus"
)

// ---- who pays ----

// The payers of the tests. The numbers are made up: a test that needs a different
// number sets it.
var (
	proPayer = aicloud.Payer{
		AccountID: "acct-pro", AccountTitle: "Pro Person", Kind: "personal", Plan: "pro",
		MonthlyLimit: 7, Models: []string{"m-fast"}, Trusted: true, CanUpgrade: true,
	}
	// A free payer's MonthlyLimit is never read: its limit is the meter's free allowance. It
	// is set to a number no test expects, so that a limit taken from it would be seen.
	freePayer = aicloud.Payer{
		AccountID: "acct-free", AccountTitle: "Free Person", Kind: "personal", Plan: "free",
		MonthlyLimit: 99, Models: []string{"m-fast"}, Free: true, Trusted: true, CanUpgrade: true,
	}
)

// The table of models of the tests: a fast model every plan includes by default, and a
// dearer one that counts four.
func rigModels() map[string]aicloud.ModelWeight {
	return map[string]aicloud.ModelWeight{
		"m-fast": {Class: "fast", Weight: 1},
		"m-dear": {Class: "dear", Weight: 4},
	}
}

const rigDefaultModel = "m-fast"

// freeSettings is the port of the free allowances, a double a test scripts, remembering how
// often it was read.
type freeSettings struct {
	mu         sync.Mutex
	allowances aicloud.FreeAllowances
	err        error
	reads      int
}

func (f *freeSettings) FreeAllowances(_ context.Context, _ string) (aicloud.FreeAllowances, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.allowances, f.err
}

func (f *freeSettings) read() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// testMeter is a meter that can run, over a store the test supplies.
func testMeter(mode aicloud.MeterMode, resolver aicloud.PayerResolver, store aicloud.QuestionStore) *aicloud.Meter {
	return &aicloud.Meter{
		Mode: mode, Resolver: resolver, Store: store, CountKey: rigCountKey,
		FreeAllowances: &freeSettings{}, Models: rigModels(), DefaultModel: rigDefaultModel,
	}
}

// recordingResolver answers who pays for each caller and remembers what it was asked.
type recordingResolver struct {
	mu       sync.Mutex
	def      aicloud.Payer
	byUser   map[string]aicloud.Payer
	err      error
	requests []aicloud.PayerRequest
}

func (r *recordingResolver) ResolvePayer(_ context.Context, req aicloud.PayerRequest) (aicloud.Payer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	if r.err != nil {
		return aicloud.Payer{}, r.err
	}
	if p, ok := r.byUser[req.UserID]; ok {
		return p, nil
	}
	return r.def, nil
}

func (r *recordingResolver) asked() []aicloud.PayerRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]aicloud.PayerRequest(nil), r.requests...)
}

// ---- the model ----

// countingLLM counts the calls that reach the model.
type countingLLM struct {
	inner ai.LLMProvider
	calls atomic.Int32
	last  atomic.Pointer[ai.ChatRequest]
}

func (c *countingLLM) Name() string { return "counting" }

func (c *countingLLM) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	c.calls.Add(1)
	c.last.Store(&req)
	return c.inner.Stream(ctx, req)
}

// The old meter rig uses an injected synthetic prepared request. Production
// routing and exact body serialization are tested with openaicompat separately.
func (c *countingLLM) PrepareGuardedChat(req ai.ChatRequest) (aicloud.PreparedChatCall, error) {
	if req.Model == "" || req.Model == ai.ModelAuto {
		req.Model = rigDefaultModel
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%v", req.Model, req.MaxTokens, req.Messages)))
	return &rigPreparedChat{llm: c, req: req, ref: aicloud.PreparedCallRef{
		Version: 1, ProviderID: "fake", ModelID: req.Model, Protocol: "chat-completions",
		BodySHA256: hex.EncodeToString(digest[:]), OutputTokenField: "max_tokens",
		MaxOutputTokens: req.MaxTokens, WireRevision: 1,
	}}, nil
}

type rigPreparedChat struct {
	llm  *countingLLM
	req  ai.ChatRequest
	ref  aicloud.PreparedCallRef
	used atomic.Bool
}

func (p *rigPreparedChat) Info() aicloud.PreparedCallRef { return p.ref }

func (p *rigPreparedChat) Stream(ctx context.Context) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		if !p.used.CompareAndSwap(false, true) {
			yield(ai.Event{Type: ai.EventError}, errors.New("replayed fake prepared call"))
			return
		}
		p.llm.calls.Add(1)
		p.llm.last.Store(&p.req)
		for ev, err := range p.llm.inner.Stream(ctx, p.req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

// ---- the rig ----

type meterRig struct {
	t        *testing.T
	ctx      context.Context
	db       dal.DB
	clock    time.Time
	llm      *countingLLM
	tokens   *recordingUsage
	resolver *recordingResolver
	free     *freeSettings
	store    aicloud.QuestionStore
	meter    *aicloud.Meter
	chain    decision.Chain
	cfg      func(*Config)
	h        *Handler
}

// withUserHeader authenticates each request as the user its X-Test-User header names.
func withUserHeader(t *testing.T) {
	t.Helper()
	prev := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = prev })
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		if uid := r.Header.Get("X-Test-User"); uid != "" {
			return &sneatauth.Token{UID: uid}, nil
		}
		return nil, errors.New("no credentials")
	}
}

func rigCountKey(accountID, periodID string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("testAccounts", accountID), "usage", periodID)
}

// newMeterRig builds a handler whose product "datatug" is metered in enforce mode,
// over the in-memory database, with a Pro payer for everyone. mutate may change any
// part before the handler is built.
func newMeterRig(t *testing.T, mutate func(*meterRig)) *meterRig {
	t.Helper()
	withUserHeader(t)
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	r := &meterRig{
		t: t, ctx: ctx, db: db, clock: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
		llm:      &countingLLM{inner: simpleLLM("hello", "m-fast")},
		tokens:   newRecordingUsage(),
		resolver: &recordingResolver{def: proPayer, byUser: map[string]aicloud.Payer{}},
		free:     &freeSettings{allowances: aicloud.FreeAllowances{FirstMonth: 3, LaterMonths: 2}},
		store:    facade4aicloud.NewQuestionStore(nil),
		chain: decision.Chain{Providers: []decision.Provider{
			deterministicDecider{fakeDecider{name: "rules", ok: true, d: decision.Decision{
				Module: decision.Scored{Value: "calendar", Confidence: 0.9}, Interaction: decision.InteractionCommand,
			}}},
		}},
	}
	r.meter = &aicloud.Meter{
		Mode: aicloud.MeterEnforce, Resolver: r.resolver, CountKey: rigCountKey,
		FreeAllowances: r.free, Models: rigModels(), DefaultModel: rigDefaultModel,
		DailyQuestions: 17, MaxInputTokens: 600, MaxOutputTokens: 300, UpgradeURL: "https://upgrade.test/plans",
	}
	if mutate != nil {
		mutate(r)
	}
	r.meter.Store = r.store
	cfg := Config{
		LLM: r.llm, Decisions: r.chain, Usage: r.tokens,
		Limits:   aicloud.Limits{DefaultDailyTokens: testDailyTokens},
		Products: []string{"sneat", "datatug"},
		Now:      func() time.Time { return r.clock },
		Meters:   map[string]*aicloud.Meter{"datatug": r.meter},
	}
	if r.cfg != nil {
		r.cfg(&cfg)
	}
	r.h = NewHandler(cfg)
	return r
}

// call is one request's options.
type call struct {
	user       string
	text       string
	id         string // interaction ID
	model      string
	maxTokens  int
	project    string
	account    string
	messages   []ai.Message
	product    string
	headers    map[string]string
	requestCtx context.Context
	// edit changes the chat request before it is sent, to set a field the call does not name.
	edit func(*ai.ChatRequest)
}

func (r *meterRig) request(method, path string, body []byte, c call) *http.Request {
	ctx := r.ctx
	if c.requestCtx != nil {
		ctx = c.requestCtx
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
	user := c.user
	if user == "" {
		user = "u1"
	}
	req.Header.Set("X-Test-User", user)
	if c.project != "" {
		req.Header.Set(HeaderProject, c.project)
	}
	if c.account != "" {
		req.Header.Set(HeaderAccount, c.account)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	return req
}

func (r *meterRig) chat(c call) *httptest.ResponseRecorder {
	r.t.Helper()
	product := c.product
	if product == "" {
		product = "datatug"
	}
	msgs := c.messages
	if msgs == nil {
		msgs = []ai.Message{{Role: ai.RoleUser, Text: c.text}}
	}
	chatReq := ai.ChatRequest{Product: product, InteractionID: c.id, Model: c.model, MaxTokens: c.maxTokens, Messages: msgs}
	if c.edit != nil {
		c.edit(&chatReq)
	}
	body, _ := json.Marshal(chatReq)
	rr := httptest.NewRecorder()
	r.h.Chat(rr, r.request(http.MethodPost, "/v0/ai/chat", body, c))
	return rr
}

func (r *meterRig) decide(c call) *httptest.ResponseRecorder {
	r.t.Helper()
	product := c.product
	if product == "" {
		product = "datatug"
	}
	tax := taxonomy()
	body, _ := json.Marshal(decision.Request{Product: product, Text: c.text, InteractionID: c.id, Taxonomy: tax})
	rr := httptest.NewRecorder()
	r.h.Decision(rr, r.request(http.MethodPost, "/v0/ai/decision", body, c))
	return rr
}

func (r *meterRig) usage(c call) *httptest.ResponseRecorder {
	r.t.Helper()
	rr := httptest.NewRecorder()
	r.h.Usage(rr, r.request(http.MethodGet, "/v0/ai/usage?product=datatug", nil, c))
	return rr
}

// answer is the allowance on the last event of a chat answer, or nil.
func (r *meterRig) answer(rr *httptest.ResponseRecorder) *ai.Allowance {
	r.t.Helper()
	if rr.Code != http.StatusOK {
		r.t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	events := decodeSSE(r.t, rr.Body.String())
	last := events[len(events)-1]
	if last.Type != ai.EventCompleted {
		r.t.Fatalf("last event = %+v", last)
	}
	if last.Usage == nil {
		return nil
	}
	return last.Usage.Allowance
}

// refusal decodes the body of a refused request.
func (r *meterRig) refusal(rr *httptest.ResponseRecorder, wantStatus int) meterErrorResponse {
	r.t.Helper()
	if rr.Code != wantStatus {
		r.t.Fatalf("status = %d, want %d: %s", rr.Code, wantStatus, rr.Body.String())
	}
	var out meterErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		r.t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return out
}

func (r *meterRig) modelCalls() int { return int(r.llm.calls.Load()) }

// ---- reading what was stored ----

func (r *meterRig) readCount(account, period string) (*dbo4aicloud.QuestionCountDbo, bool) {
	r.t.Helper()
	d := &dbo4aicloud.QuestionCountDbo{}
	err := r.db.Get(r.ctx, record.NewRecordWithData(rigCountKey(account, period), d))
	if record.IsNotFound(err) {
		return d, false
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return d, true
}

// used is what the account's count says now.
func (r *meterRig) used(account string) int64 {
	r.t.Helper()
	d, _ := r.readCount(account, aicloud.PeriodID(r.clock))
	return d.Used
}

func (r *meterRig) readQuestion(user, key string) (*dbo4aicloud.QuestionDbo, bool) {
	r.t.Helper()
	d := &dbo4aicloud.QuestionDbo{}
	err := r.db.Get(r.ctx, record.NewRecordWithData(dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDocID("datatug", user, key)), d))
	if record.IsNotFound(err) {
		return d, false
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return d, true
}

func (r *meterRig) readDay(user string) int64 {
	r.t.Helper()
	d := &dbo4aicloud.QuestionDayDbo{}
	key := dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionDayCollection, dbo4aicloud.DocID("datatug", user, r.clock.Format("2006-01-02")))
	if err := r.db.Get(r.ctx, record.NewRecordWithData(key, d)); err != nil && !record.IsNotFound(err) {
		r.t.Fatal(err)
	}
	return d.Questions
}

// firstMonth is the month recorded as a person's first, or "" if none is.
func (r *meterRig) firstMonth(user string) string {
	r.t.Helper()
	d := &dbo4aicloud.QuestionPersonDbo{}
	key := dbo4aicloud.InfrastructureKey(dbo4aicloud.QuestionPersonCollection, dbo4aicloud.PersonDocID("datatug", user))
	if err := r.db.Get(r.ctx, record.NewRecordWithData(key, d)); err != nil && !record.IsNotFound(err) {
		r.t.Fatal(err)
	}
	return d.FirstPeriodID
}

// everythingStored is every record the meter stores, as text: the questions, the days
// and the counts of the accounts named.
func (r *meterRig) everythingStored(accounts ...string) string {
	r.t.Helper()
	var parts []string
	for _, collection := range []string{dbo4aicloud.QuestionCollection, dbo4aicloud.QuestionDayCollection, dbo4aicloud.QuestionPersonCollection} {
		query := dal.From(dal.NewCollectionRef(collection, "", dbo4aicloud.InfrastructureRootKey())).NewQuery().
			SelectIntoRecord(func() record.Record {
				return record.NewRecordWithData(record.NewIncompleteKey(collection, reflect.String, dbo4aicloud.InfrastructureRootKey()), new(map[string]any)).SetError(nil)
			})
		records, err := dal.ExecuteQueryAndReadAllToRecords(r.ctx, query, r.db)
		if err != nil {
			r.t.Fatalf("read %s: %v", collection, err)
		}
		for _, rec := range records {
			raw, _ := json.Marshal(rec.Data(), json.Deterministic(true))
			parts = append(parts, fmt.Sprintf("%v=%s", rec.Key().ID, raw))
		}
	}
	for _, account := range accounts {
		for _, period := range []string{"2026-10", "2026-11"} {
			if d, ok := r.readCount(account, period); ok {
				raw, _ := json.Marshal(d, json.Deterministic(true))
				parts = append(parts, string(raw))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// ---- what is logged ----

var (
	logMu    sync.Mutex
	logLines []string
	logOnce  sync.Once
)

type captureHandler struct{}

func (captureHandler) Log(_ context.Context, e logus.LogEntry) error {
	logMu.Lock()
	defer logMu.Unlock()
	logLines = append(logLines, fmt.Sprintf(e.MessageFormat, e.MessageArgs...))
	return nil
}

// capturedLogs starts capturing log lines (once per process) and returns a function
// that reads everything logged since this call.
func capturedLogs(t *testing.T) func() string {
	t.Helper()
	logOnce.Do(func() { logus.AddLogEntryHandler(captureHandler{}) })
	logMu.Lock()
	from := len(logLines)
	logMu.Unlock()
	return func() string {
		logMu.Lock()
		defer logMu.Unlock()
		return strings.Join(logLines[from:], "\n")
	}
}

// ---- stores that fail ----

// scriptedStore is an aicloud.QuestionStore a test scripts, remembering what it was
// asked. A call with no script goes to inner, if there is one, else answers with
// nothing.
type scriptedStore struct {
	inner          aicloud.QuestionStore
	contextChanged func(context.Context, aicloud.AdmitRequest) (bool, error)
	admit          func(context.Context, aicloud.AdmitRequest) (aicloud.AdmitResult, error)
	count          func(context.Context, *record.Key) (aicloud.QuestionCount, error)
	first          func(ctx context.Context, product, userID string) (string, error)
	giveBack       func(context.Context, aicloud.GiveBackRequest) error

	mu     sync.Mutex
	admits []aicloud.AdmitRequest
	gives  []aicloud.GiveBackRequest
}

func (s *scriptedStore) ContextChanged(ctx context.Context, req aicloud.AdmitRequest) (bool, error) {
	if s.contextChanged != nil {
		return s.contextChanged(ctx, req)
	}
	if s.inner != nil {
		return s.inner.ContextChanged(ctx, req)
	}
	return false, nil
}

func (s *scriptedStore) Admit(ctx context.Context, req aicloud.AdmitRequest) (aicloud.AdmitResult, error) {
	s.mu.Lock()
	s.admits = append(s.admits, req)
	s.mu.Unlock()
	switch {
	case s.admit != nil:
		return s.admit(ctx, req)
	case s.inner != nil:
		return s.inner.Admit(ctx, req)
	}
	return aicloud.AdmitResult{}, nil
}

func (s *scriptedStore) GiveBack(ctx context.Context, req aicloud.GiveBackRequest) error {
	s.mu.Lock()
	s.gives = append(s.gives, req)
	s.mu.Unlock()
	switch {
	case s.giveBack != nil:
		return s.giveBack(ctx, req)
	case s.inner != nil:
		return s.inner.GiveBack(ctx, req)
	}
	return nil
}

func (s *scriptedStore) Count(ctx context.Context, key *record.Key) (aicloud.QuestionCount, error) {
	switch {
	case s.count != nil:
		return s.count(ctx, key)
	case s.inner != nil:
		return s.inner.Count(ctx, key)
	}
	return aicloud.QuestionCount{}, nil
}

func (s *scriptedStore) FirstPeriod(ctx context.Context, product, userID string) (string, error) {
	switch {
	case s.first != nil:
		return s.first(ctx, product, userID)
	case s.inner != nil:
		return s.inner.FirstPeriod(ctx, product, userID)
	}
	return "", nil
}

// blockingLLM starts a stream and never produces output until the request is cancelled.
// With silent set it does not even say it has started.
type blockingLLM struct {
	started chan struct{}
	silent  bool
}

func (b *blockingLLM) Name() string { return "blocking" }

func (b *blockingLLM) Stream(ctx context.Context, _ ai.ChatRequest) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		if !b.silent && !yield(ai.Event{Type: ai.EventStarted, Provider: "fake", Model: "m-fast"}, nil) {
			return
		}
		close(b.started)
		<-ctx.Done()
	}
}
