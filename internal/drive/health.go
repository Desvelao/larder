package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

// Health states, from best to worst. Unknown means the drive does not report.
const (
	HealthOK      = "ok"
	HealthUnknown = "unknown"
	HealthWarning = "warning"
	HealthFailing = "failing"
)

// hotCelsius is the temperature from which a drive is reported as too warm.
const hotCelsius = 55

// Health is what a drive's SMART data says about it.
type Health struct {
	Status       string   `json:"status"`
	TemperatureC *int     `json:"temperatureC,omitempty"`
	Reallocated  *int64   `json:"reallocatedSectors,omitempty"`
	Pending      *int64   `json:"pendingSectors,omitempty"`
	Unreadable   *int64   `json:"uncorrectableSectors,omitempty"`
	Reasons      []string `json:"reasons"`
}

// HealthReader reads the health of a connected drive. It never mounts or
// writes to it.
type HealthReader interface {
	Health(ctx context.Context, d Drive) (Health, error)
}

// Unknown is the health of a drive that reports nothing.
func Unknown(reason string) Health {
	return Health{Status: HealthUnknown, Reasons: []string{reason}}
}

// readings are the raw values a verdict is based on.
type readings struct {
	passed       *bool
	temperature  *int
	reallocated  *int64
	pending      *int64
	unreadable   *int64
	nvmeCritical bool
}

func assess(r readings) Health {
	h := Health{Status: HealthOK, TemperatureC: r.temperature, Reallocated: r.reallocated,
		Pending: r.pending, Unreadable: r.unreadable, Reasons: []string{}}
	worsen := func(status, reason string) {
		if h.Status != HealthFailing {
			h.Status = status
		}
		h.Reasons = append(h.Reasons, reason)
	}
	count := func(n *int64, what string) {
		if n != nil && *n > 0 {
			worsen(HealthWarning, fmt.Sprintf("%d %s", *n, what))
		}
	}
	if r.passed != nil && !*r.passed {
		worsen(HealthFailing, "the drive reports that it is failing (SMART self-assessment)")
	}
	if r.nvmeCritical {
		worsen(HealthFailing, "the drive reports a critical warning")
	}
	count(r.reallocated, "reallocated sectors")
	count(r.pending, "sectors waiting to be reallocated")
	count(r.unreadable, "uncorrectable sectors or media errors")
	if r.temperature != nil && *r.temperature >= hotCelsius {
		worsen(HealthWarning, fmt.Sprintf("running hot (%d °C)", *r.temperature))
	}
	if r.passed == nil && r.temperature == nil && r.reallocated == nil && len(h.Reasons) == 0 {
		return Unknown("this drive or its USB adapter does not report SMART data")
	}
	return h
}

// ParseSmartctl reads the output of "smartctl --json".
func ParseSmartctl(data []byte) (Health, error) {
	var out struct {
		SmartStatus *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature *struct {
			Current int `json:"current"`
		} `json:"temperature"`
		ATA *struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value int64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe *struct {
			CriticalWarning int   `json:"critical_warning"`
			MediaErrors     int64 `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return Health{}, fmt.Errorf("unreadable smartctl output: %w", err)
	}
	var r readings
	if out.SmartStatus != nil {
		r.passed = &out.SmartStatus.Passed
	}
	if out.Temperature != nil && out.Temperature.Current > 0 {
		r.temperature = &out.Temperature.Current
	}
	if out.ATA != nil {
		for _, a := range out.ATA.Table {
			v := a.Raw.Value
			switch a.ID {
			case 5:
				r.reallocated = &v
			case 197:
				r.pending = &v
			case 198:
				r.unreadable = &v
			}
		}
	}
	if out.NVMe != nil {
		r.nvmeCritical = out.NVMe.CriticalWarning != 0
		r.unreadable = &out.NVMe.MediaErrors
	}
	return assess(r), nil
}

var diskPattern = regexp.MustCompile(`^/dev/(sd[a-z]+|nvme[0-9]+n[0-9]+)$`)

// smartctl asks a whole disk for its SMART data. Every option only reads.
func smartctl(ctx context.Context, device string) (Health, error) {
	if !diskPattern.MatchString(filepath.Clean(device)) {
		return Unknown("no disk device to ask"), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var last Health
	// Many USB adapters only answer when told they bridge to a SATA disk.
	for _, kind := range []string{"auto", "sat"} {
		// smartctl's exit status flags findings too, so the JSON decides.
		out, err := exec.CommandContext(ctx, "smartctl", "--json=c", "--health", "--attributes", "--device="+kind, device).Output()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return Health{}, fmt.Errorf("cannot run smartctl: %w", err)
		}
		h, err := ParseSmartctl(out)
		if err != nil {
			return Health{}, err
		}
		if h.Status != HealthUnknown {
			return h, nil
		}
		last = h
	}
	return last, nil
}
