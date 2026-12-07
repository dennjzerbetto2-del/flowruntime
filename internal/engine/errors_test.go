package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestFlowErrorDoesNotExposeCause(t *testing.T) {
	secret := "Bearer top.secret.value"
	flowErr := &FlowError{Code: "FLOW_UPSTREAM_ERROR", Message: "upstream request failed", Cause: errors.New(secret)}
	if strings.Contains(flowErr.Error(), secret) || strings.Contains(flowErr.Error(), "top.secret.value") {
		t.Fatalf("FlowError leaked cause: %q", flowErr.Error())
	}
	if !errors.Is(flowErr, flowErr.Cause) {
		t.Fatal("FlowError must preserve cause unwrapping")
	}
}

func TestSafeExecutionErrorCode(t *testing.T) {
	flowErr := &FlowError{Code: "FLOW_UPSTREAM_ERROR", Message: "failed", Cause: errors.New("secret=do-not-persist")}
	if got := safeExecutionErrorCode(flowErr); got != "FLOW_UPSTREAM_ERROR" {
		t.Fatalf("safeExecutionErrorCode()=%q", got)
	}
	if got := safeExecutionErrorCode(errors.New("secret=do-not-persist")); got != "FLOW_INTERNAL_ERROR" {
		t.Fatalf("unknown error code=%q", got)
	}
}
