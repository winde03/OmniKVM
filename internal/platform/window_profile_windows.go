package platform

import (
	"time"

	"omnikvm/internal/window"
)

func (s *sharedWindow) SetStreamProfile(p window.Profile) {
	s.mu.Lock()
	if s.profile.Game != p.Game || s.profile.DisableVideo != p.DisableVideo {
		s.stopGameLocked()
	}
	s.profile = p
	s.mu.Unlock()
}

func (s *sharedWindow) encodeCapture(buf []byte, w, h int, previous picture, lossless bool) picture {
	s.mu.Lock()
	profile := s.profile
	s.mu.Unlock()
	return encodePixels(buf, w, h, previous, lossless, profile, time.Now())
}
