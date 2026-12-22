package discovery

// Waiting returns how many callers wait for a refresh.
func (s *Service) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.active {
		n += p.waiters
	}
	return n
}
