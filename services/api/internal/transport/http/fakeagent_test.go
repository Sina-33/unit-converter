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
	//: When set, every call fails with this error.
	err error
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
