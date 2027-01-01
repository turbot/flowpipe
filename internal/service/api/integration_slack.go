package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/slack-go/slack"
	"github.com/turbot/flowpipe/internal/es/command"
	"github.com/turbot/flowpipe/internal/es/db"
	"github.com/turbot/flowpipe/internal/es/event"
	"github.com/turbot/flowpipe/internal/es/execution"
	"github.com/turbot/flowpipe/internal/output"
	"github.com/turbot/flowpipe/internal/resources"
	"github.com/turbot/flowpipe/internal/service/api/common"
	"github.com/turbot/flowpipe/internal/types"
	"github.com/turbot/flowpipe/internal/util"
	"github.com/turbot/go-kit/helpers"
	"github.com/turbot/pipe-fittings/v2/constants"
	"github.com/turbot/pipe-fittings/v2/perr"
	"github.com/turbot/pipe-fittings/v2/schema"
)

type slackResponse struct {
	ExecutionID         string
	PipelineExecutionID string
	StepExecutionID     string
	User                string
	Value               any
	ResponseUrl         string
	Prompt              string
	isFinished          bool
	Ts                  string
}

func (s slackResponse) ValueAsString() string {
	switch t := s.Value.(type) {
	case string:
		return t
	case []string:
		return strings.Join(s.Value.([]string), ", ")
	default:
		return fmt.Sprintf("%v", s.Value)
	}
}

type slackUpdate struct {
	Text            string  `json:"text"`
	ReplaceOriginal bool    `json:"replace_original"`
	ResponseType    *string `json:"response_type,omitempty"`
	ThreadTs        *string `json:"thread_ts,omitempty"`
}

func (api *APIService) slackPostHandler(c *gin.Context) {
	var e perr.ErrorModel
	var uri types.InputIDHash
	if err := c.ShouldBindUri(&uri); err != nil {
		common.AbortWithError(c, err)
		return
	}

	// support for omitting the type in the url
	if !strings.HasPrefix(uri.ID, "slack.") {
		uri.ID = fmt.Sprintf("slack.%s", uri.ID)
	}

	// verify hash
	hashString, err := util.CalculateHashFromGlobalSalt(uri.ID)
	if err != nil {
		errors.As(err, &e)
		common.AbortWithError(c, e)
		return
	}
	if !util.HashEqual(hashString, uri.Hash) {
		common.AbortWithError(c, perr.UnauthorizedWithMessage("invalid hash"))
		return
	}

	bodyBytes, err := io.ReadAll(c.Request.Body)
	if err != nil {
		common.AbortWithError(c, perr.InternalWithMessage("unable to read body content"))
		return
	}

	if err := verifySlackSignature(uri.ID, c.Request.Header, bodyBytes); err != nil {
		// slog is off by default, so the refusal also goes to the server's own output
		output.RenderServerOutput(c.Request.Context(), types.NewServerOutputError(types.NewServerOutputPrefix(time.Now(), "flowpipe"), "refused a reply to "+uri.ID, err))
		common.AbortWithError(c, err)
		return
	}

	resp, err := parseSlackResponse(bodyBytes)
	if err != nil {
		common.AbortWithError(c, perr.InternalWithMessage("error parsing body content"))
		return
	}
	if !resp.isFinished { // acknowledge received event but take no further action
		c.Status(200)
		return
	}

	eventPublished, stepExec, err := api.finishInputStep(resp.ExecutionID, resp.PipelineExecutionID, resp.StepExecutionID, resp.Value)
	if err != nil {
		errors.As(err, &e)
		switch e.Status {
		case http.StatusNotFound: // exec/pexec/sexec not found, replace card cannot succeed
			c.Status(200)
			_ = updateSlackMessage(resp.ResponseUrl, "Pipeline instance not found on server", nil)
			return
		case http.StatusBadRequest: // submitted value invalid, can retry
			c.Status(200)
			_ = updateSlackMessage(resp.ResponseUrl, fmt.Sprintf("Error validating submitted response: %s - please amend the response to a valid option and try again", e.Detail), &resp.Ts)
			return
		case http.StatusInternalServerError: // error submitting event, can retry
			_ = updateSlackMessage(resp.ResponseUrl, fmt.Sprintf("Error encountered when responding: %s - please try again", e.Detail), &resp.Ts)
			return
		}
	} else if !eventPublished { // only event this is false & we don't have error is that we've already processed the step
		common.AbortWithError(c, perr.ConflictWithMessage("already processed"))
		replyMsg := fmt.Sprintf("%s\n<@%s> this was already responded to previously", resp.Prompt, resp.User)
		_ = updateSlackMessage(resp.ResponseUrl, replyMsg, nil)
		return
	} else {
		c.Status(200)
		labels, err := parseLabelsFromValues(stepExec.Input, resp.Value)
		prompt := resp.Prompt
		if !strings.HasPrefix(prompt, "*") {
			prompt = fmt.Sprintf("*%s*", resp.Prompt)
		}

		if err != nil {
			replyMsg := fmt.Sprintf("%s\n<@%s> responded: %s", prompt, resp.User, resp.ValueAsString())
			_ = updateSlackMessage(resp.ResponseUrl, replyMsg, nil)
			return
		}
		replyMsg := fmt.Sprintf("%s\n<@%s> responded: %s", prompt, resp.User, labels)
		_ = updateSlackMessage(resp.ResponseUrl, replyMsg, nil)
		return
	}
}

// verifySlackSignature checks that Slack signed this request with the integration's signing_secret, no more than five
// minutes ago. An integration with no signing_secret has nothing to check against, so its replies are accepted.
//
// The errors are shown in the server log and in the response. slack-go's own errors are never passed on: the one for a
// wrong signature contains the right one.
func verifySlackSignature(integrationName string, header http.Header, body []byte) error {
	integration, err := db.GetIntegration(integrationName)
	if err != nil {
		return perr.UnauthorizedWithMessage("the integration's settings could not be read")
	}
	slackIntegration, ok := integration.(*resources.SlackIntegration)
	if !ok {
		return perr.UnauthorizedWithMessage("the integration's settings could not be read")
	}
	if slackIntegration.SigningSecret == nil {
		return nil
	}

	verifier, err := slack.NewSecretsVerifier(header, *slackIntegration.SigningSecret)
	switch {
	case errors.Is(err, slack.ErrInvalidConfiguration):
		return perr.UnauthorizedWithMessage("signing_secret is set but empty")
	case errors.Is(err, slack.ErrMissingHeaders):
		return perr.UnauthorizedWithMessage("the request has no Slack signature or timestamp")
	case errors.Is(err, slack.ErrExpiredTimestamp):
		return perr.UnauthorizedWithMessage("the request's timestamp is more than five minutes from this server's time")
	case err != nil:
		return perr.UnauthorizedWithMessage("the request's Slack signature or timestamp is malformed")
	}

	if _, err := verifier.Write(body); err != nil {
		return perr.UnauthorizedWithMessage("the request's Slack signature could not be checked")
	}
	if err := verifier.Ensure(); err != nil {
		return perr.UnauthorizedWithMessage("the request's signature does not match signing_secret, check it is the Signing Secret of the Slack app")
	}
	return nil
}

func parseSlackResponse(bodyBytes []byte) (slackResponse, error) {
	var response slackResponse
	var values []string
	var encodedPayload string
	var in slack.InteractionCallback

	decodedBody, err := url.QueryUnescape(string(bodyBytes))
	if err != nil {
		return response, err
	}
	decodedBody = decodedBody[8:] // strip non-json prefix
	err = json.Unmarshal([]byte(decodedBody), &in)
	if err != nil {
		return response, err
	}

	response.isFinished = false
	for _, action := range in.ActionCallback.BlockActions {
		if strings.HasPrefix(action.ActionID, "finished") {
			response.isFinished = true
		}
	}
	if !response.isFinished {
		return response, nil
	}

	response.User = in.User.Name
	response.ResponseUrl = in.ResponseURL
	response.Ts = in.Message.Timestamp

	firstBlock := in.Message.Blocks.BlockSet[0]
	isMultiSelect := false
	switch firstBlock.BlockType() {
	case slack.MBTSection:
		fb := firstBlock.(*slack.SectionBlock)
		response.Prompt = fb.Text.Text
		encodedPayload = fb.BlockID
		values = append(values, in.ActionCallback.BlockActions[0].Value)
	case slack.MBTInput:
		fb := firstBlock.(*slack.InputBlock)
		response.Prompt = fb.Label.Text
		encodedPayload = fb.BlockID
		for _, vs := range in.BlockActionState.Values {
			for _, v := range vs {
				switch v.Type {
				case "static_select":
					values = append(values, v.SelectedOption.Value)
				case "multi_static_select":
					isMultiSelect = true
					for _, selected := range v.SelectedOptions {
						values = append(values, selected.Value)
					}
				case "plain_text_input":
					values = append(values, v.Value)
				default:
					// ignore
				}
			}
		}
	default:
		return response, perr.BadRequestWithMessage("unexpected payload received from slack")
	}

	payload, err := decodePayload(encodedPayload)
	if err != nil {
		return response, fmt.Errorf("error parsing execution id payload: %s", err.Error())
	}
	response.ExecutionID = payload.ExecutionID
	response.PipelineExecutionID = payload.PipelineExecutionID
	response.StepExecutionID = payload.StepExecutionID

	// value can be nil, string or []string
	if isMultiSelect {
		response.Value = values
	} else {
		response.Value = values[0]
	}

	return response, nil
}

func updateSlackMessage(responseUrl string, newMessage string, ts *string) error {
	msg := slackUpdate{
		Text:            newMessage,
		ReplaceOriginal: true,
	}
	if ts != nil {
		rt := "in_channel"
		msg.ReplaceOriginal = false
		msg.ThreadTs = ts
		msg.ResponseType = &rt
	}
	jsonMsg, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	//nolint: gosec // variable url is by design
	_, err = http.Post(responseUrl, "application/json", bytes.NewBuffer(jsonMsg))
	if err != nil {
		return err
	}

	return nil
}

func decodePayload(input string) (JSONPayload, error) {
	b64decoded, err := base64.StdEncoding.DecodeString(input)
	if err != nil {
		return JSONPayload{}, err
	}
	var out JSONPayload
	err = json.Unmarshal(b64decoded, &out)
	if err != nil {
		return JSONPayload{}, err
	}

	return out, nil
}

func parseLabelsFromValues(input resources.Input, values any) (string, error) {
	valueKeyLabels := make(map[string]string)

	if input[schema.AttributeTypeType] == "text" {
		return values.(string), nil
	}

	if options, ok := input[schema.AttributeTypeOptions].([]any); ok {
		for _, o := range options {
			option := o.(map[string]any)
			if v, ok := option[schema.AttributeTypeValue].(string); ok {
				valueKeyLabels[v] = v // default to using value as labels are optional
				if l, ok := option[schema.AttributeTypeLabel].(string); ok {
					valueKeyLabels[v] = l // overwrite with separate label
				}
			} else {
				return "", fmt.Errorf("input contained option without value")
			}
		}
	}

	switch t := values.(type) {
	case string:
		v := t
		if label, ok := valueKeyLabels[v]; ok {
			return label, nil
		}
		return v, nil
	case []string:
		var out []string
		vs := t
		for _, v := range vs {
			if label, ok := valueKeyLabels[v]; ok {
				out = append(out, label)
			} else {
				out = append(out, v)
			}
		}
		return strings.Join(out, ", "), nil
	default:
		return "", fmt.Errorf("unsupported value type")
	}
}

func validValues(values any, stepInput resources.Input) bool {
	inputType := stepInput[schema.AttributeTypeType].(string)
	if inputType == constants.InputTypeText {
		return true
	}
	var allowed []string
	if !helpers.IsNil(stepInput[schema.AttributeTypeOptions]) {
		for _, o := range stepInput[schema.AttributeTypeOptions].([]any) {
			option := o.(map[string]any)
			allowed = append(allowed, option[schema.AttributeTypeValue].(string))
		}
	}

	switch v := values.(type) {
	case string:
		return slices.Contains(allowed, v)
	case []string:
		for _, x := range v {
			if !slices.Contains(allowed, x) {
				return false
			}
		}
		return true
	case []any:
		for _, x := range v {
			if !slices.Contains(allowed, x.(string)) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (api *APIService) finishInputStep(execId string, pExecId string, sExecId string, value any) (bool, *execution.StepExecution, error) {

	plannerMutex := event.GetEventStoreMutex(execId)
	plannerMutex.Lock()
	defer func() {
		if plannerMutex != nil {
			plannerMutex.Unlock()
		}
	}()

	ex, err := execution.GetExecution(execId)
	if err != nil {
		return false, nil, perr.NotFoundWithMessage(fmt.Sprintf("execution %s not found", execId))
	}

	pipelineExecution := ex.PipelineExecutions[pExecId]
	if pipelineExecution == nil {
		return false, nil, perr.NotFoundWithMessage(fmt.Sprintf("pipeline execution %s not found", pExecId))
	}

	pipelineDefn, err := ex.PipelineDefinition(pExecId)
	if err != nil {
		return false, nil, perr.InternalWithMessage(fmt.Sprintf("error getting pipeline definition: %s", err.Error()))
	}

	stepExecution := pipelineExecution.StepExecutions[sExecId]
	if stepExecution == nil {
		return false, nil, perr.NotFoundWithMessage(fmt.Sprintf("step execution %s not found", sExecId))
	}

	stepDefn := pipelineDefn.GetStep(stepExecution.Name)

	if stepExecution.Status == "finished" || pipelineExecution.IsFinished() || pipelineExecution.IsFinishing() {
		// step already processed
		return false, stepExecution, nil
	}

	if !validValues(value, stepExecution.Input) {
		return false, nil, perr.BadRequestWithMessage(fmt.Sprintf("invalid value(s) '%v' specified", value))
	}

	out := resources.Output{
		Data: map[string]any{
			"value": value,
		},
		Status: "finished",
	}

	err = command.EndStepFromApi(ex, stepExecution, pipelineDefn, stepDefn, &out, api.EsService.EventBus)
	if err != nil {
		return false, nil, perr.InternalWithMessage(fmt.Sprintf("error raising step finished event: %s", err.Error()))
	}

	err = execution.ReleasePipelineExecutionStepSemaphore(stepExecution.PipelineExecutionID, stepDefn)
	if err != nil {
		return false, nil, perr.InternalWithMessage(fmt.Sprintf("error releasing step semaphore: %s", err.Error()))
	}

	return true, stepExecution, nil
}
