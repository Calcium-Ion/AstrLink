package contract

import "fmt"

// RequestRecovery is metadata only; it never includes request/error bodies.
type RequestRecovery struct {
	PathID          RecoveryPathID `json:"path_id,omitempty"`
	PathName        string         `json:"path_name,omitempty"`
	PathVersion     string         `json:"path_version,omitempty"`
	StepID          string         `json:"step_id,omitempty"`
	UpstreamModel   string         `json:"upstream_model,omitempty"`
	ServiceKeyID    string         `json:"service_key_id,omitempty"`
	ServiceKeyLabel string         `json:"service_key_label,omitempty"`
	ServiceKeyHint  string         `json:"service_key_hint,omitempty"`
	Action          string         `json:"action,omitempty"`
	Reason          string         `json:"reason,omitempty"`
	DelayMS         int            `json:"delay_ms"`
	StopReason      string         `json:"stop_reason,omitempty"`
}

func (recovery RequestRecovery) Validate() error {
	if recovery.PathID != "" {
		if err := recovery.PathID.Validate(); err != nil {
			return err
		}
	}
	for name, value := range map[string]string{"path_name": recovery.PathName, "path_version": recovery.PathVersion, "step_id": recovery.StepID} {
		if err := validateBoundedText(name, value, 128, true); err != nil {
			return err
		}
	}
	if err := validateBoundedText("upstream_model", recovery.UpstreamModel, 256, true); err != nil {
		return err
	}
	if recovery.ServiceKeyID != "" {
		if err := ValidateServiceKeyID(recovery.ServiceKeyID); err != nil {
			return fmt.Errorf("service_key_id: %w", err)
		}
	}
	if err := validateBoundedText("service_key_label", recovery.ServiceKeyLabel, 64, true); err != nil {
		return err
	}
	if err := validateBoundedText("service_key_hint", recovery.ServiceKeyHint, 16, true); err != nil {
		return err
	}
	if recovery.ServiceKeyHint != "" && containsServiceKeyCredentialLeak(recovery.ServiceKeyHint) {
		return fmt.Errorf("service_key_hint must not contain credential material")
	}
	if recovery.Action != "" && recovery.Action != "retry" && recovery.Action != "failover" {
		return fmt.Errorf("invalid recovery action")
	}
	if recovery.DelayMS < 0 || recovery.DelayMS > 60000 {
		return fmt.Errorf("invalid recovery delay")
	}
	if err := validateBoundedText("recovery reason", recovery.Reason, 128, true); err != nil {
		return err
	}
	return validateBoundedText("recovery stop reason", recovery.StopReason, 128, true)
}
