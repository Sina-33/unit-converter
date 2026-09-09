package http_test

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/sina-33/agentos/services/api/internal/agentclient"
)

// fakeAgent stands in for the Python runtime. The runtime's own behaviour is
// tested in its suite; what matters here is that the control plane dispatches
// the right thing and reacts correctly when it fails.
type fakeAgent struct {
	mu      sync.Mutex
	runs    []agentclient.RunRequest
	resumes []agentclient.ResumeRequest
	cancels []uuid.UUID
	ingests []agentclient.IngestRequest
	probes  []uuid.UUID
	//: When set, every call fails with this error.
	err error
	//: Separate from err so a test can fail discovery while the rest of the
	//: runtime stays healthy, which is the realistic failure shape.
	probeErr error
}

func newFakeAgent() *fakeAgent { return &fakeAgent{} }

func (f *fakeAgent) Run(_ context.Context, req agentclient.RunRequest) (*agentclient.Ack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.runs = append(f.runs, req)
	return &agentclient.Ack{ContractVersion: agentclient.ContractVersion, Status: "running", Accepted: true}, nil
}

func (f *fakeAgent) Resume(_ context.Context, req agentclient.ResumeRequest) (*agentclient.Ack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.resumes = append(f.resumes, req)
	return &agentclient.Ack{ContractVersion: agentclient.ContractVersion, Status: "running", Accepted: true}, nil
}

func (f *fakeAgent) Cancel(_ context.Context, missionID uuid.UUID) (*agentclient.Ack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.cancels = append(f.cancels, missionID)
	return &agentclient.Ack{ContractVersion: agentclient.ContractVersion, Status: "cancelling"}, nil
}

func (f *fakeAgent) failWith(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeAgent) lastRun() (agentclient.RunRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) == 0 {
		return agentclient.RunRequest{}, false
	}
	return f.runs[len(f.runs)-1], true
}

func (f *fakeAgent) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func (f *fakeAgent) resumeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.resumes)
}

func (f *fakeAgent) cancelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cancels)
}

func (f *fakeAgent) Ingest(_ context.Context, req agentclient.IngestRequest) (*agentclient.Ack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.ingests = append(f.ingests, req)
	return &agentclient.Ack{ContractVersion: agentclient.ContractVersion, Status: "indexing", Accepted: true}, nil
}

func (f *fakeAgent) Tools(_ context.Context, _ uuid.UUID) (*agentclient.ToolInventory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &agentclient.ToolInventory{
		ContractVersion: agentclient.ContractVersion,
		Tools: []agentclient.ToolDescriptor{
			{Name: "search_knowledge_base", Source: "builtin", Tags: []string{"rag"}},
			{Name: "web_research", Source: "builtin", Network: true},
		},
		Agents: []agentclient.AgentSpec{
			{Name: "knowledge-agent", Tools: []string{"search_knowledge_base"}},
		},
		Models: map[string]string{"supervisor": "test-model"},
	}, nil
}

func (f *fakeAgent) ProbeMCP(_ context.Context, _, serverID uuid.UUID) (*agentclient.MCPProbeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes = append(f.probes, serverID)
	if f.probeErr != nil {
		return nil, f.probeErr
	}
	return &agentclient.MCPProbeResult{
		ContractVersion: agentclient.ContractVersion,
		Status:          "connected",
		Tools: []agentclient.DiscoveredTool{
			{Name: "lookup_ticket", Description: "Look up a support ticket."},
		},
	}, nil
}

func (f *fakeAgent) Status(_ context.Context) (*agentclient.RuntimeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &agentclient.RuntimeStatus{
		ContractVersion: agentclient.ContractVersion,
		Status:          "ok",
		Checks:          map[string]string{"database": "ok"},
	}, nil
}

func (f *fakeAgent) lastIngest() (agentclient.IngestRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ingests) == 0 {
		return agentclient.IngestRequest{}, false
	}
	return f.ingests[len(f.ingests)-1], true
}

func (f *fakeAgent) ingestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.ingests)
}

func (f *fakeAgent) failProbeWith(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probeErr = err
}
