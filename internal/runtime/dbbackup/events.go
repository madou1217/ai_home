package dbbackup

import "sync"

var servicesByDir sync.Map

// Subscribe 订阅服务状态变更（备份任务进度、健康自检、监控新采样、设置更新）。
// 通知为尽力非阻塞合并：调用方收到通知后读取一次 Overview 即可。
func (s *Service) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 8)
	s.subMu.Lock()
	if s.subs == nil {
		s.subs = make(map[chan struct{}]struct{})
	}
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.subMu.Lock()
			delete(s.subs, ch)
			s.subMu.Unlock()
			close(ch)
		})
	}
	return ch, cancel
}

func (s *Service) notifySubs() {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
