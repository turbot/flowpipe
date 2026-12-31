package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/suite"
	localcmdconfig "github.com/turbot/flowpipe/internal/cmdconfig"
	"github.com/turbot/flowpipe/internal/es/event"
	"github.com/turbot/flowpipe/internal/es/execution"
	"github.com/turbot/flowpipe/internal/output"
	"github.com/turbot/flowpipe/internal/primitive"
	"github.com/turbot/flowpipe/internal/service/api"
	"github.com/turbot/flowpipe/internal/service/manager"
	"github.com/turbot/flowpipe/internal/util"
	"github.com/turbot/pipe-fittings/v2/cache"
	"github.com/turbot/pipe-fittings/v2/constants"
)

const testSigningSecret = "test-signing-secret"

const testMod = `
mod "reply_mod" {
  title = "Input replies"
}

pipeline "button" {
  step "input" "ask" {
    notifier = notifier["default"]
    type     = "button"
    prompt   = "Deploy + restart?"
    option "yes" {
      label = "Approve"
    }
    option "no" {
      label = "Deny"
    }
  }
  output "answer" {
    value = step.input.ask.value
  }
}

pipeline "select" {
  step "input" "ask" {
    notifier = notifier["default"]
    type     = "select"
    prompt   = "Which region?"
    option "us" {
      label = "US East"
    }
    option "eu" {
      label = "EU West"
    }
  }
  output "answer" {
    value = step.input.ask.value
  }
}

pipeline "multiselect" {
  step "input" "ask" {
    notifier = notifier["default"]
    type     = "multiselect"
    prompt   = "Which regions?"
    option "us" {
      label = "US East"
    }
    option "eu" {
      label = "EU West"
    }
    option "ap" {
      label = "AP South"
    }
  }
  output "answer" {
    value = step.input.ask.value
  }
}

pipeline "text" {
  step "input" "ask" {
    notifier = notifier["default"]
    type     = "text"
    prompt   = "Why?"
  }
  output "answer" {
    value = step.input.ask.value
  }
}

pipeline "hooked" {
  output "answer" {
    value = "ran"
  }
}

trigger "http" "on_call" {
  pipeline = pipeline.hooked
}
`

const testConfig = `
integration "slack" "signed" {
  token          = "test-token"
  signing_secret = "` + testSigningSecret + `"
}

integration "slack" "unsigned" {
  token = "test-token"
}

integration "slack" "empty" {
  token          = "test-token"
  signing_secret = ""
}

integration "msteams" "team" {
  webhook_url = "http://localhost/unused"
}
`

// InputReplyTestSuite runs real pipelines that wait on an input step, and answers them over HTTP.
type InputReplyTestSuite struct {
	suite.Suite

	manager *manager.Manager
	router  *gin.Engine

	// stands in for Slack's response_url: every message Flowpipe sends to it
	slackMessages chan string
	slackServer   *httptest.Server

	// the server log: what the server prints, plus slog
	serverLog *os.File
	restore   func()
}

func TestInputReplySuite(t *testing.T) {
	t.Setenv("RUN_MODE", "TEST_ES")
	t.Setenv("FLOWPIPE_INSTALL_DIR", t.TempDir())
	suite.Run(t, new(InputReplyTestSuite))
}

func (s *InputReplyTestSuite) SetupSuite() {
	modDir := s.T().TempDir()
	s.Require().NoError(os.WriteFile(filepath.Join(modDir, "mod.fp"), []byte(testMod), 0600))
	s.Require().NoError(os.WriteFile(filepath.Join(modDir, "integration.fpc"), []byte(testConfig), 0600))

	serverLog, err := os.Create(filepath.Join(s.T().TempDir(), "server.log"))
	s.Require().NoError(err)
	s.serverLog = serverLog

	stdout, logger, serverMode, modLocation := os.Stdout, slog.Default(), output.IsServerMode, viper.Get(constants.ArgModLocation)
	s.restore = func() {
		os.Stdout = stdout
		slog.SetDefault(logger)
		output.IsServerMode = serverMode
		viper.Set(constants.ArgModLocation, modLocation)
	}
	os.Stdout = serverLog
	slog.SetDefault(slog.New(slog.NewJSONHandler(serverLog, &slog.HandlerOptions{Level: slog.LevelDebug})))
	output.IsServerMode = true

	cache.ResetAllCache()
	viper.SetDefault("main.version", "0.0.0-test.0")
	viper.SetDefault(constants.ArgProcessRetention, 604800)
	localcmdconfig.SetAppSpecificConstants()
	viper.Set(constants.ArgModLocation, modDir)

	m, err := manager.NewManager(context.Background(), manager.WithESService()).Start()
	s.Require().NoError(err)
	s.manager = m
	cache.GetCache().SetWithTTL("salt", "test-salt", time.Hour)

	gin.SetMode(gin.TestMode)
	apiService, err := api.NewAPIService(context.Background(), m.ESService)
	s.Require().NoError(err)
	s.router = gin.New()
	group := s.router.Group("/api/latest")
	apiService.IntegrationCallbackRegisterAPI(group)
	apiService.FormRegisterAPI(group)
	apiService.WebhookRegisterAPI(group)

	s.slackMessages = make(chan string, 100)
	s.slackServer = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.slackMessages <- string(body)
	}))
}

func (s *InputReplyTestSuite) TearDownSuite() {
	s.slackServer.Close()
	s.NoError(s.manager.Stop())
	s.restore()
	s.NoError(s.serverLog.Close())
}

// waitingStep is an input step that is waiting for its answer. Its status is "starting" until the answer comes.
type waitingStep struct {
	inputType   string
	executionID string
	pipelineID  string
	stepID      string
}

// ask runs a pipeline and returns once its input step is waiting.
func (s *InputReplyTestSuite) ask(inputType string) waitingStep {
	cmd := event.NewExecutionQueueForPipeline("", "reply_mod.pipeline."+inputType)
	s.Require().NoError(s.manager.ESService.Send(cmd))

	step := waitingStep{inputType: inputType, executionID: cmd.Event.ExecutionID, pipelineID: cmd.PipelineQueue.PipelineExecutionID}
	s.waitFor("the input step to start", func() bool {
		s.readExecution(step, func(pex *execution.PipelineExecution) {
			for id, sex := range pex.StepExecutions {
				if sex.Status == "starting" {
					step.stepID = id
				}
			}
		})
		return step.stepID != ""
	})
	return step
}

func (s *InputReplyTestSuite) waitFor(what string, done func() bool) {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	s.Require().Fail("timed out waiting for " + what)
}

func (s *InputReplyTestSuite) readExecution(step waitingStep, read func(*execution.PipelineExecution)) {
	mutex := event.GetEventStoreMutex(step.executionID)
	mutex.Lock()
	defer mutex.Unlock()
	ex, err := execution.GetExecution(step.executionID)
	if err != nil {
		return // not recorded yet
	}
	if pex := ex.PipelineExecutions[step.pipelineID]; pex != nil {
		read(pex)
	}
}

func (s *InputReplyTestSuite) requireWaiting(step waitingStep) {
	status := ""
	s.readExecution(step, func(pex *execution.PipelineExecution) { status = pex.StepExecutions[step.stepID].Status })
	s.Require().Equal("starting", status, "the step must still be waiting")
}

func (s *InputReplyTestSuite) requireAnswer(step waitingStep, want any) {
	var got any
	s.waitFor("the pipeline to finish", func() bool {
		finished := false
		s.readExecution(step, func(pex *execution.PipelineExecution) {
			finished = pex.Status == "finished"
			got = pex.PipelineOutput["answer"]
		})
		return finished
	})
	s.Equal(want, got)
}

// slackReply is the body Slack posts when a person answers the message Flowpipe sent for the step.
func (s *InputReplyTestSuite) slackReply(step waitingStep, values ...string) []byte {
	var options []primitive.InputIntegrationResponseOption
	for _, v := range []string{"yes", "no"} {
		options = append(options, primitive.InputIntegrationResponseOption{Label: &v, Value: &v})
	}
	sent := primitive.NewInputIntegrationSlack(primitive.InputIntegrationBase{
		ExecutionID:         step.executionID,
		PipelineExecutionID: step.pipelineID,
		StepExecutionID:     step.stepID,
	})
	creator := primitive.InputStepMessageCreator{Prompt: "Deploy + restart?", InputType: step.inputType}
	blocks, err := creator.SlackMessage(&sent, options)
	s.Require().NoError(err)

	action := map[string]any{"block_id": "action_block", "action_id": "finished", "type": "button", "value": "submit"}
	state := map[string]any{}
	switch step.inputType {
	case "button":
		action = map[string]any{"block_id": "action_block", "action_id": "finished_0", "type": "button", "value": values[0]}
	case "select":
		state = map[string]any{"type": "static_select", "selected_option": map[string]any{"value": values[0]}}
	case "multiselect":
		var selected []any
		for _, v := range values {
			selected = append(selected, map[string]any{"value": v})
		}
		state = map[string]any{"type": "multi_static_select", "selected_options": selected}
	case "text":
		state = map[string]any{"type": "plain_text_input", "value": values[0]}
	}

	payload, err := json.Marshal(map[string]any{
		"type":         "block_actions",
		"user":         map[string]any{"id": "U1", "name": "approver"},
		"response_url": s.slackServer.URL,
		"message":      map[string]any{"ts": "1.2", "blocks": blocks.BlockSet},
		"actions":      []any{action},
		"state":        map[string]any{"values": map[string]any{"block": map[string]any{"finished": state}}},
	})
	s.Require().NoError(err)
	return []byte("payload=" + url.QueryEscape(string(payload)))
}

// sign follows Slack's published recipe by hand, so the test does not lean on the library the server uses.
func sign(secret string, at time.Time, body []byte) http.Header {
	timestamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + timestamp + ":"))
	mac.Write(body)
	header := http.Header{}
	header.Set("X-Slack-Request-Timestamp", timestamp)
	header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	return header
}

func (s *InputReplyTestSuite) post(path string, header http.Header, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/latest"+path, bytes.NewReader(body))
	for k, v := range header {
		req.Header[k] = v
	}
	recorder := httptest.NewRecorder()
	s.router.ServeHTTP(recorder, req)
	return recorder
}

func (s *InputReplyTestSuite) postToIntegration(kind, name string, header http.Header, body []byte) *httptest.ResponseRecorder {
	hash, err := util.CalculateHashFromGlobalSalt(kind + "." + name)
	s.Require().NoError(err)
	return s.post(fmt.Sprintf("/integration/%s/%s/%s", kind, name, hash), header, body)
}

// takeSlackMessages returns what Flowpipe has sent to the response_url. The handler sends before it returns.
func (s *InputReplyTestSuite) takeSlackMessages() []string {
	var messages []string
	for {
		select {
		case m := <-s.slackMessages:
			messages = append(messages, m)
		default:
			return messages
		}
	}
}

func (s *InputReplyTestSuite) TestSlackSignedReplyAnswersTheStep() {
	for _, tc := range []struct {
		inputType string
		values    []string
		want      any
		message   string
	}{
		{"button", []string{"yes"}, "yes", "responded: Approve"},
		{"select", []string{"eu"}, "eu", "responded: EU West"},
		{"multiselect", []string{"us", "ap"}, []any{"us", "ap"}, "responded: US East, AP South"},
		{"text", []string{"a+b café"}, "a+b café", "responded: a+b café"},
	} {
		s.Run(tc.inputType, func() {
			step := s.ask(tc.inputType)
			body := s.slackReply(step, tc.values...)

			resp := s.postToIntegration("slack", "signed", sign(testSigningSecret, time.Now(), body), body)

			s.Equal(http.StatusOK, resp.Code)
			messages := s.takeSlackMessages()
			s.Require().Len(messages, 1)
			s.Contains(messages[0], tc.message)
			s.requireAnswer(step, tc.want)
		})
	}
}

func (s *InputReplyTestSuite) TestSlackReplyIsRefusedWithoutAValidSignature() {
	for _, tc := range []struct {
		name        string
		integration string
		header      func(body []byte) http.Header
		reason      string
	}{
		{"missing", "signed", func(_ []byte) http.Header {
			return http.Header{}
		}, "the request has no Slack signature or timestamp"},
		{"wrong secret", "signed", func(body []byte) http.Header {
			return sign("another-secret", time.Now(), body)
		}, "does not match signing_secret"},
		{"signature of another body", "signed", func(_ []byte) http.Header {
			return sign(testSigningSecret, time.Now(), []byte("payload=%7B%7D"))
		}, "does not match signing_secret"},
		{"six minutes old", "signed", func(body []byte) http.Header {
			return sign(testSigningSecret, time.Now().Add(-6*time.Minute), body)
		}, "timestamp is more than five minutes"},
		{"malformed", "signed", func(body []byte) http.Header {
			header := sign(testSigningSecret, time.Now(), body)
			header.Set("X-Slack-Signature", "v0=not-hex")
			return header
		}, "signature or timestamp is malformed"},
		{"empty signing_secret", "empty", func(body []byte) http.Header {
			return sign("", time.Now(), body)
		}, "signing_secret is set but empty"},
		{"unreadable settings", "unknown", func(body []byte) http.Header {
			return sign(testSigningSecret, time.Now(), body)
		}, "settings could not be read"},
	} {
		s.Run(tc.name, func() {
			step := s.ask("button")
			body := s.slackReply(step, "yes")
			header := tc.header(body)
			logStart, err := s.serverLog.Seek(0, io.SeekCurrent)
			s.Require().NoError(err)

			resp := s.postToIntegration("slack", tc.integration, header, body)

			s.Equal(http.StatusUnauthorized, resp.Code)
			s.Empty(s.takeSlackMessages(), "a refused reply must not make Flowpipe call the address it names")
			s.requireWaiting(step)

			log, err := os.ReadFile(s.serverLog.Name())
			s.Require().NoError(err)
			refusal := string(log[logStart:])
			printed := ""
			for _, line := range strings.Split(refusal, "\n") {
				if strings.Contains(line, "refused a reply to slack."+tc.integration) {
					printed = line
				}
			}
			s.Contains(printed, tc.reason, "the server's own output must say why")

			// neither the log nor the response may help to forge a reply
			for _, text := range []string{refusal, resp.Body.String()} {
				s.NotContains(text, testSigningSecret)
				if sent := strings.TrimPrefix(header.Get("X-Slack-Signature"), "v0="); sent != "" {
					s.NotContains(text, sent)
				}
				if at, err := strconv.ParseInt(header.Get("X-Slack-Request-Timestamp"), 10, 64); err == nil {
					right := sign(testSigningSecret, time.Unix(at, 0), body).Get("X-Slack-Signature")
					s.NotContains(text, strings.TrimPrefix(right, "v0="))
				}
			}

			// the approver can still answer
			resp = s.postToIntegration("slack", "signed", sign(testSigningSecret, time.Now(), body), body)
			s.Equal(http.StatusOK, resp.Code)
			s.Len(s.takeSlackMessages(), 1)
			s.requireAnswer(step, "yes")
		})
	}
}

func (s *InputReplyTestSuite) TestSlackReplyWithoutSigningSecretWorksUnsigned() {
	step := s.ask("button")

	resp := s.postToIntegration("slack", "unsigned", nil, s.slackReply(step, "yes"))

	s.Equal(http.StatusOK, resp.Code)
	s.Len(s.takeSlackMessages(), 1)
	s.requireAnswer(step, "yes")
}

func (s *InputReplyTestSuite) TestOtherRepliesNeedNoSlackSignature() {
	s.Run("msteams", func() {
		step := s.ask("button")
		token, err := util.CalculateHashFromGlobalSalt(step.stepID)
		s.Require().NoError(err)
		body, err := json.Marshal(map[string]string{
			"value":                 "yes",
			"execution_id":          step.executionID,
			"pipeline_execution_id": step.pipelineID,
			"step_execution_id":     step.stepID,
			"step_execution_token":  token,
		})
		s.Require().NoError(err)

		resp := s.postToIntegration("msteams", "team", nil, body)

		s.Equal(http.StatusOK, resp.Code)
		s.requireAnswer(step, "yes")
	})

	s.Run("web form", func() {
		step := s.ask("button")
		id := strings.TrimPrefix(step.stepID, "sexec_")
		hash, err := util.CalculateHashFromGlobalSalt(id)
		s.Require().NoError(err)

		resp := s.post(fmt.Sprintf("/form/%s/%s/submit", id, hash), nil, []byte(`{"ask":"yes"}`))

		s.Equal(http.StatusOK, resp.Code, resp.Body.String())
		s.requireAnswer(step, "yes")
	})

	s.Run("webhook trigger", func() {
		salt, err := util.GetModSaltOrDefault()
		s.Require().NoError(err)
		hash, err := util.CalculateHash("on_call", salt)
		s.Require().NoError(err)

		resp := s.post(fmt.Sprintf("/hook/on_call/%s", hash), nil, []byte(`{}`))

		s.Equal(http.StatusOK, resp.Code, resp.Body.String())
	})
}
