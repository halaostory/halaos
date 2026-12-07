package govfiling

import (
	"encoding/json"
	"testing"
)

func TestCPFPlaybookTemplate(t *testing.T) {
	pb, ok := playbookTemplate("cpf_contribution")
	if !ok {
		t.Fatal("no CPF template")
	}
	if err := pb.Validate(); err != nil {
		t.Fatalf("template does not validate: %v", err)
	}
	if pb.UsesCredentials() {
		t.Error("CPF template must not need stored credentials (Singpass QR login)")
	}
	if !pb.ConfirmFinal {
		t.Error("CPF template must ask for confirmation before submitting")
	}
	b, _ := json.Marshal(pb)
	if !hasPlaceholders(b) {
		t.Error("template selectors should be marked for recording")
	}
	if !(&resolvedPlaybook{Playbook: *pb}).recordingPending() {
		t.Error("recordingPending should be true for the raw template")
	}
	if _, ok := playbookTemplate("sss_r3"); ok {
		t.Error("unexpected template")
	}
}
