package drive

import (
	"context"
	"strings"
	"testing"
)

func TestParseSmartctl(t *testing.T) {
	ata := func(passed, reallocated, pending, temp string) string {
		return `{"smart_status":{"passed":` + passed + `},"temperature":{"current":` + temp + `},"ata_smart_attributes":{"table":[
			{"id":5,"raw":{"value":` + reallocated + `}},{"id":9,"raw":{"value":999}},{"id":197,"raw":{"value":` + pending + `}}]}}`
	}
	for name, tc := range map[string]struct{ json, status, reason string }{
		"healthy":        {ata("true", "0", "0", "34"), HealthOK, ""},
		"failing":        {ata("false", "0", "0", "34"), HealthFailing, "failing"},
		"failing wins":   {ata("false", "8", "0", "60"), HealthFailing, "8 reallocated"},
		"reallocated":    {ata("true", "8", "0", "34"), HealthWarning, "8 reallocated"},
		"pending":        {ata("true", "0", "2", "34"), HealthWarning, "2 sectors waiting"},
		"hot":            {ata("true", "0", "0", "60"), HealthWarning, "running hot"},
		"nvme critical":  {`{"smart_status":{"passed":true},"nvme_smart_health_information_log":{"critical_warning":4,"media_errors":0}}`, HealthFailing, "critical"},
		"unsupported":    {`{"smartctl":{"exit_status":2}}`, HealthUnknown, "does not report"},
		"nvme with errs": {`{"smart_status":{"passed":true},"nvme_smart_health_information_log":{"media_errors":3}}`, HealthWarning, "3 uncorrectable"},
	} {
		h, err := ParseSmartctl([]byte(tc.json))
		if err != nil || h.Status != tc.status || !strings.Contains(strings.Join(h.Reasons, ";"), tc.reason) {
			t.Errorf("%s: %+v %v", name, h, err)
		}
	}
	if _, err := ParseSmartctl([]byte("garbage")); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSmartctlOnlyAsksDisks(t *testing.T) {
	for _, device := range []string{"", "/etc/passwd", "/dev/sda1", "-x", "/dev/../etc/sda"} {
		if h, err := smartctl(context.Background(), device); err != nil || h.Status != HealthUnknown {
			t.Errorf("%q: %+v %v", device, h, err)
		}
	}
}
