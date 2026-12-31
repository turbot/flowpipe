package estest

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/es/event"
	"github.com/turbot/flowpipe/internal/es/execution"
	"github.com/turbot/flowpipe/internal/resources"
	"github.com/turbot/pipe-fittings/v2/cache"
)

// seedExecution puts an execution with no pipeline execution into the execution cache, the state a test can read in
// the gap between the execution existing and the pipeline_queued event being handled.
func seedExecution(t *testing.T, executionID, pipelineName string) *execution.ExecutionInMemory {
	t.Helper()

	ex := &execution.ExecutionInMemory{
		Execution: execution.Execution{
			ID:                 executionID,
			Status:             "finished",
			PipelineExecutions: map[string]*execution.PipelineExecution{},
		},
	}
	require.True(t, cache.GetCache().SetWithTTL(executionID, ex, time.Minute))

	// IsComplete reads the pipeline definition: one with no steps is complete once the pipeline execution has no steps.
	require.True(t, cache.GetCache().SetWithTTL("local.pipeline."+pipelineName, &resources.Pipeline{}, time.Minute))

	return ex
}

// recordPipelineExecutionLater records the pipeline execution after a delay, under the event store mutex like the
// event handlers do.
func recordPipelineExecutionLater(executionID string, ex *execution.ExecutionInMemory, pex *execution.PipelineExecution, delay time.Duration) *sync.WaitGroup {
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(delay)

		mutex := event.GetEventStoreMutex(executionID)
		mutex.Lock()
		defer mutex.Unlock()
		ex.PipelineExecutions[pex.ID] = pex
	}()
	return wg
}

func TestGetPipelineExAndWaitWaitsForPipelineExecutionToBeRecorded(t *testing.T) {
	executionID := "exec_estest_wait_recorded_late"
	pipelineName := "estest_wait_recorded_late"
	pexID := "pexec_estest_wait_recorded_late"

	ex := seedExecution(t, executionID, pipelineName)
	pex := &execution.PipelineExecution{ID: pexID, Name: "local.pipeline." + pipelineName, Status: "finished"}

	// recorded after the helper's first read, well inside its 40 x 50ms budget
	wg := recordPipelineExecutionLater(executionID, ex, pex, 300*time.Millisecond)
	defer wg.Wait()

	gotEx, gotPex, err := getPipelineExAndWait(nil, &event.Event{ExecutionID: executionID}, pexID, 50*time.Millisecond, 40, "finished")

	require.NoError(t, err)
	require.NotNil(t, gotEx)
	require.NotNil(t, gotPex)
	assert.Equal(t, pexID, gotPex.ID)
}

func TestGetPipelineExAndWaitNotFoundOnlyAfterTheWholeBudget(t *testing.T) {
	executionID := "exec_estest_wait_never_recorded"
	seedExecution(t, executionID, "estest_wait_never_recorded")

	waitTime := 50 * time.Millisecond
	waitRetry := 4

	start := time.Now()
	gotEx, gotPex, err := getPipelineExAndWait(nil, &event.Event{ExecutionID: executionID}, "pexec_estest_wait_never_recorded", waitTime, waitRetry, "finished")
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "not found"), err.Error())
	assert.Nil(t, gotEx)
	assert.Nil(t, gotPex)
	assert.GreaterOrEqual(t, elapsed, time.Duration(waitRetry)*waitTime, "the 'not found' error came back before the wait budget ran out")
}

func TestGetPipelineExWaitForStepStartedWaitsForPipelineExecutionToBeRecorded(t *testing.T) {
	executionID := "exec_estest_step_wait_recorded_late"
	pipelineName := "estest_step_wait_recorded_late"
	pexID := "pexec_estest_step_wait_recorded_late"

	ex := seedExecution(t, executionID, pipelineName)
	pex := &execution.PipelineExecution{
		ID:     pexID,
		Name:   "local.pipeline." + pipelineName,
		Status: "started",
		StepExecutions: map[string]*execution.StepExecution{
			"sexec_1": {ID: "sexec_1", Name: "transform.one", Status: "started"},
		},
	}

	wg := recordPipelineExecutionLater(executionID, ex, pex, 300*time.Millisecond)
	defer wg.Wait()

	_, gotPex, gotStep, err := getPipelineExWaitForStepStarted(nil, &event.Event{ExecutionID: executionID}, pexID, 50*time.Millisecond, 40, "transform.one")

	require.NoError(t, err)
	require.NotNil(t, gotPex)
	require.NotNil(t, gotStep)
	assert.Equal(t, "transform.one", gotStep.Name)
}

func TestGetPipelineExWaitForStepStartedNotFoundOnlyAfterTheWholeBudget(t *testing.T) {
	executionID := "exec_estest_step_wait_never_recorded"
	seedExecution(t, executionID, "estest_step_wait_never_recorded")

	waitTime := 50 * time.Millisecond
	waitRetry := 4

	start := time.Now()
	_, gotPex, gotStep, err := getPipelineExWaitForStepStarted(nil, &event.Event{ExecutionID: executionID}, "pexec_estest_step_wait_never_recorded", waitTime, waitRetry, "transform.one")
	elapsed := time.Since(start)

	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "not found"), err.Error())
	assert.Nil(t, gotPex)
	assert.Nil(t, gotStep)
	assert.GreaterOrEqual(t, elapsed, time.Duration(waitRetry)*waitTime, "the 'not found' error came back before the wait budget ran out")
}
