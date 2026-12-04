//go:build windows && !yozoradev

package presence

import "time"

func (e *Engine) stepDev(time.Time) bool      { return false }
func (e *Engine) fillDevStatusLocked(*Status) {}
func (e *Engine) devActiveLocked() bool       { return false }
