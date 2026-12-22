package steps

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kunchenguid/no-mistakes/internal/agent"
	"github.com/kunchenguid/no-mistakes/internal/pipeline/steps/internal/stepstest"
)

// Shared helpers are owned by stepstest; these aliases keep call sites short.
var (
	gitCmd                      = stepstest.GitCmd
	gitStatusPorcelain          = stepstest.GitStatusPorcelain
	lastCommitMessage           = stepstest.LastCommitMessage
	setupGitRepo                = stepstest.SetupGitRepo
	newTestContext              = stepstest.NewTestContext
	fakeCLIEnv                  = stepstest.FakeCLIEnv
	fakeCLIBinDir               = stepstest.FakeCLIBinDir
	linkTestBinary              = stepstest.LinkFakeCLI
	fakeGH                      = stepstest.FakeGH
	fakeGHWithBase              = stepstest.FakeGHWithBase
	fakeBitbucketEnv            = stepstest.FakeBitbucketEnv
	fakeGlab                    = stepstest.FakeGlab
	recordReviewApproval        = stepstest.RecordReviewApproval
	newTestContextWithDBRecords = stepstest.NewTestContextWithDBRecords
	fakeCIGH                    = stepstest.FakeCIGH
	fakeCIGHMergeable           = stepstest.FakeCIGHMergeable
	fakeCIGHMergeableError      = stepstest.FakeCIGHMergeableError
	fakeCIGHStateError          = stepstest.FakeCIGHStateError
	fakeCIGHChecksError         = stepstest.FakeCIGHChecksError
	fakeCIGHSequenceMergeable   = stepstest.FakeCIGHSequenceMergeable
	fakeCIGHSequence            = stepstest.FakeCIGHSequence
	fakeCIGHLoggedSequence      = stepstest.FakeCIGHLoggedSequence
	fakeCIGHNoChecks            = stepstest.FakeCIGHNoChecks
	fakeCIGlab                  = stepstest.FakeCIGlab
	fakeCIGlabConflict          = stepstest.FakeCIGlabConflict
	fakeCIGlabWithTrace         = stepstest.FakeCIGlabWithTrace
	fakeCIGlabSequence          = stepstest.FakeCIGlabSequence
	runGitDirect                = stepstest.RunGitDirect
)

type mockAgent struct {
	name  string
	runFn func(ctx context.Context, opts agent.RunOpts) (*agent.Result, error)
	calls []agent.RunOpts
}

func (m *mockAgent) Name() string { return m.name }

func (m *mockAgent) Run(ctx context.Context, opts agent.RunOpts) (*agent.Result, error) {
	m.calls = append(m.calls, opts)
	if m.runFn != nil {
		return m.runFn(ctx, opts)
	}
	return &agent.Result{}, nil
}

func (m *mockAgent) Close() error { return nil }

type fakeBitbucketPRAPI struct {
	server         *httptest.Server
	listCalls      int
	createCalls    int
	updateCalls    int
	lastAuthHeader string
	lastCreateBody string
	lastUpdateBody string
	existingPRID   int
	existingPRURL  string
	createdPRURL   string
}

func newFakeBitbucketPRAPI(t *testing.T, existingPRID int, existingPRURL string) *fakeBitbucketPRAPI {
	t.Helper()

	api := &fakeBitbucketPRAPI{
		existingPRID:  existingPRID,
		existingPRURL: existingPRURL,
		createdPRURL:  "https://bitbucket.org/test/repo/pull-requests/99",
	}

	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.lastAuthHeader = r.Header.Get("Authorization")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pullrequests":
			api.listCalls++
			w.Header().Set("Content-Type", "application/json")
			if api.existingPRID == 0 {
				fmt.Fprint(w, `{"values":[]}`)
				return
			}
			fmt.Fprintf(w, `{"values":[{"id":%d,"links":{"html":{"href":%q}}}]}`,
				api.existingPRID,
				api.existingPRURL,
			)
		case r.Method == http.MethodPost && r.URL.Path == "/2.0/repositories/test/repo/pullrequests":
			api.createCalls++
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read create body: %v", err)
			}
			api.lastCreateBody = string(body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"id":99,"links":{"html":{"href":%q}}}`,
				api.createdPRURL,
			)
		case r.Method == http.MethodPut && r.URL.Path == fmt.Sprintf("/2.0/repositories/test/repo/pullrequests/%d", api.existingPRID):
			api.updateCalls++
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read update body: %v", err)
			}
			api.lastUpdateBody = string(body)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":%d,"links":{"html":{"href":%q}}}`,
				api.existingPRID,
				api.existingPRURL,
			)
		default:
			t.Fatalf("unexpected Bitbucket PR API request: %s %s", r.Method, r.URL.String())
		}
	}))
	t.Cleanup(api.server.Close)

	return api
}

type fakeBitbucketCIAPI struct {
	server         *httptest.Server
	prState        string
	statusesJSON   string
	pipelinesJSON  string
	stepsJSON      string
	stepLog        string
	stepsByPath    map[string]string
	stepLogsByPath map[string]string
	prSourceSHA    string
	prStateCalls   int
	statusesCalls  int
	pipelinesCalls int
	stepsCalls     int
	stepLogCalls   int
	lastAuthHeader string
	lastStatusesQ  string
	lastPipelineQ  string
}

func newFakeBitbucketCIAPI(t *testing.T, prState, statusesJSON string) *fakeBitbucketCIAPI {
	t.Helper()

	api := &fakeBitbucketCIAPI{
		prState:      prState,
		statusesJSON: statusesJSON,
	}

	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.lastAuthHeader = r.Header.Get("Authorization")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pullrequests/42":
			api.prStateCalls++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":42,"state":%q,"source":{"commit":{"hash":%q}}}`, api.prState, api.prSourceSHA)
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pullrequests/42/statuses":
			api.statusesCalls++
			api.lastStatusesQ = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, api.statusesJSON)
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pipelines" && api.pipelinesJSON != "":
			api.pipelinesCalls++
			api.lastPipelineQ = r.URL.Query().Get("target.commit.hash")
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, api.pipelinesJSON)
		case r.Method == http.MethodGet && api.stepsByPath[r.URL.Path] != "":
			api.stepsCalls++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, api.stepsByPath[r.URL.Path])
		case r.Method == http.MethodGet && api.stepLogsByPath[r.URL.Path] != "":
			api.stepLogCalls++
			fmt.Fprint(w, api.stepLogsByPath[r.URL.Path])
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pipelines/{pipeline-1}/steps" && api.stepsJSON != "":
			api.stepsCalls++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, api.stepsJSON)
		case r.Method == http.MethodGet && r.URL.Path == "/2.0/repositories/test/repo/pipelines/{pipeline-1}/steps/{step-1}/log" && api.stepLog != "":
			api.stepLogCalls++
			fmt.Fprint(w, api.stepLog)
		default:
			t.Fatalf("unexpected Bitbucket CI API request: %s %s", r.Method, r.URL.String())
		}
	}))
	t.Cleanup(api.server.Close)

	return api
}
