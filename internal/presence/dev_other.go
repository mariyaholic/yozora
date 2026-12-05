//go:build windows && !yozoradev

package presence

import "time"

func (e *Engine) stepDev(time.Time, bool) bool      { return false }
func (e *Engine) fillDevStatusLocked(*Status, bool) {}
func (e *Engine) devActiveLocked() bool             { return false }
func (e *Engine) devOverMediaLocked() bool          { return false }
