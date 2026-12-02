package runner

import (
	"context"
	"time"

	"server-backup/internal/drive"
)

// healthTTL is how long a reading is shown before the drive is asked again.
const healthTTL = 10 * time.Minute

type healthEntry struct {
	health  *drive.Health
	device  string
	at      time.Time
	reading bool
}

func (e *Engine) readHealth(ctx context.Context, d drive.Drive) drive.Health {
	reader, ok := e.rawDrives.(drive.HealthReader)
	if !ok {
		return drive.Unknown("health readings are not available")
	}
	h, err := reader.Health(ctx, d)
	if err != nil {
		return drive.Unknown(err.Error())
	}
	return h
}

// cachedHealth returns the last reading of d, nil while the first is under way,
// and refreshes it in the background: a drive can take seconds to answer.
func (e *Engine) cachedHealth(d drive.Drive) *drive.Health {
	e.healthMu.Lock()
	defer e.healthMu.Unlock()
	entry := e.health[d.UUID]
	if entry == nil || entry.device != d.Device {
		entry = &healthEntry{device: d.Device}
		e.health[d.UUID] = entry
	}
	if !entry.reading && time.Since(entry.at) > healthTTL {
		entry.reading = true
		go func() {
			h := e.readHealth(context.Background(), d)
			e.healthMu.Lock()
			defer e.healthMu.Unlock()
			entry.health, entry.at, entry.reading = &h, time.Now(), false
		}()
	}
	return entry.health
}

// forgetHealth drops readings of drives that are gone, so that a reconnected
// drive is asked again.
func (e *Engine) forgetHealth(present map[string]bool) {
	e.healthMu.Lock()
	defer e.healthMu.Unlock()
	for uuid := range e.health {
		if !present[uuid] {
			delete(e.health, uuid)
		}
	}
}
