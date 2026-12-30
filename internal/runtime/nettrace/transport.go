package nettrace

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/accountegress"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
)

type observedRoundTripper struct {
	service     *Service
	base        http.RoundTripper
	defaultMeta Meta
}

func (rt *observedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || rt == nil || rt.service == nil {
		return rt.base.RoundTrip(req)
	}
	ctx := req.Context()
	// Avoid double-wrapping when transports nest (e.g. accountHandshakeTransport -> raw transport).
	if _, already := ctx.Value(observedFlagKey{}).(bool); already {
		return rt.base.RoundTrip(req)
	}
	ctx = context.WithValue(ctx, observedFlagKey{}, true)

	started := time.Now()
	targetHost := ""
	endpoint := ""
	if req.URL != nil {
		targetHost = req.URL.Hostname()
		endpoint = req.URL.Path
	}
	meta := rt.service.resolveMeta(ctx, rt.defaultMeta, endpoint)
	if meta.Transport == "" {
		meta.Transport = "http"
	}
	entry := rt.service.startInFlight(meta, req.Method, targetHost, started)

	var dnsStart, tlsStart time.Time
	var dnsMS, tlsMS, ttfbMS atomic.Int64
	var remoteIP atomic.Value

	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) {
			dnsStart = time.Now()
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			if !dnsStart.IsZero() {
				dnsMS.Store(time.Since(dnsStart).Milliseconds())
			}
		},
		TLSHandshakeStart: func() {
			tlsStart = time.Now()
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			if !tlsStart.IsZero() {
				tlsMS.Store(time.Since(tlsStart).Milliseconds())
			}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Conn != nil && info.Conn.RemoteAddr() != nil {
				host, _, err := net.SplitHostPort(info.Conn.RemoteAddr().String())
				if err != nil {
					host = info.Conn.RemoteAddr().String()
				}
				remoteIP.Store(host)
			}
		},
		GotFirstResponseByte: func() {
			ms := time.Since(started).Milliseconds()
			ttfbMS.Store(ms)
			entry.ttfbMS.Store(ms)
			if entry.uploadEnd.Load() == 0 {
				entry.uploadEnd.Store(time.Now().UnixNano())
			}
		},
	}
	outReq := req.Clone(httptrace.WithClientTrace(ctx, trace))
	if outReq.Body != nil && outReq.Body != http.NoBody {
		outReq.Body = &countingReadCloser{
			rc: outReq.Body,
			onRead: func(n int64) {
				entry.txBytes.Add(n)
			},
			onDone: func() {
				entry.uploadEnd.CompareAndSwap(0, time.Now().UnixNano())
			},
		}
		if outReq.GetBody != nil {
			origGetBody := outReq.GetBody
			outReq.GetBody = func() (io.ReadCloser, error) {
				body, err := origGetBody()
				if err != nil || body == nil {
					return body, err
				}
				return &countingReadCloser{
					rc: body,
					onRead: func(n int64) {
						entry.txBytes.Add(n)
					},
					onDone: func() {
						entry.uploadEnd.CompareAndSwap(0, time.Now().UnixNano())
					},
				}, nil
			}
		}
	}

	resp, err := rt.base.RoundTrip(outReq)
	hostHint := meta.HostRouteHint
	if ipStr, ok := remoteIP.Load().(string); ok && ipStr != "" {
		if ip := net.ParseIP(ipStr); ip != nil && isFakeIPv4(ip) && meta.EgressProxy == "" {
			hostHint = "utun (fake-ip " + ipStr + ")"
		}
	}
	if err != nil {
		now := time.Now()
		durMS := max(int64(1), now.Sub(started).Milliseconds())
		tx := entry.txBytes.Load()
		txDurMS := durMS
		if upEnd := entry.uploadEnd.Load(); upEnd > 0 {
			txDurMS = max(int64(1), time.Unix(0, upEnd).Sub(started).Milliseconds())
		}
		rt.service.finishInFlight(entry)
		rt.service.RecordDirect(TraceRecord{
			TimestampMS:    now.UnixMilli(),
			StartedAtMS:    started.UnixMilli(),
			RequestID:      meta.RequestID,
			Category:       meta.Category,
			Provider:       meta.Provider,
			AccountRef:     meta.AccountRef,
			SessionID:      meta.SessionID,
			Model:          meta.Model,
			Method:         req.Method,
			TargetHost:     targetHost,
			Endpoint:       meta.Endpoint,
			Transport:      meta.Transport,
			EgressMode:     meta.EgressMode,
			EgressProxy:    meta.EgressProxy,
			EgressNodeID:   meta.EgressNodeID,
			EgressNodeName: meta.EgressNodeName,
			EgressExitIP:   meta.EgressExitIP,
			EgressRegion:   meta.EgressRegion,
			HostRouteHint:  hostHint,
			StatusCode:     0,
			ErrorCode:      classifyErrorCode(err),
			ErrorDetail:    err.Error(),
			DurationMS:     durMS,
			DNSMs:          dnsMS.Load(),
			TLSMs:          tlsMS.Load(),
			TTFBMs:         ttfbMS.Load(),
			TxBytes:        tx,
			RxBytes:        0,
			TxBps:          bytesPerSecond(tx, txDurMS),
			RxBps:          0,
		})
		return nil, err
	}

	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		meta.Transport = "sse"
		entry.meta.Transport = "sse"
	}
	_, isUpgradedStream := resp.Body.(io.ReadWriteCloser)
	if resp.Body == nil || resp.Body == http.NoBody || resp.StatusCode == http.StatusSwitchingProtocols || isUpgradedStream {
		now := time.Now()
		durMS := max(int64(1), now.Sub(started).Milliseconds())
		tx := entry.txBytes.Load()
		errCode := ""
		if resp.StatusCode >= 400 {
			errCode = http.StatusText(resp.StatusCode)
		}
		rt.service.finishInFlight(entry)
		rt.service.RecordDirect(TraceRecord{
			TimestampMS:    now.UnixMilli(),
			StartedAtMS:    started.UnixMilli(),
			RequestID:      meta.RequestID,
			Category:       meta.Category,
			Provider:       meta.Provider,
			AccountRef:     meta.AccountRef,
			SessionID:      meta.SessionID,
			Model:          meta.Model,
			Method:         req.Method,
			TargetHost:     targetHost,
			Endpoint:       meta.Endpoint,
			Transport:      meta.Transport,
			EgressMode:     meta.EgressMode,
			EgressProxy:    meta.EgressProxy,
			EgressNodeID:   meta.EgressNodeID,
			EgressNodeName: meta.EgressNodeName,
			EgressExitIP:   meta.EgressExitIP,
			EgressRegion:   meta.EgressRegion,
			HostRouteHint:  hostHint,
			StatusCode:     resp.StatusCode,
			ErrorCode:      errCode,
			DurationMS:     durMS,
			DNSMs:          dnsMS.Load(),
			TLSMs:          tlsMS.Load(),
			TTFBMs:         ttfbMS.Load(),
			TxBytes:        tx,
			RxBytes:        0,
			TxBps:          bytesPerSecond(tx, durMS),
			RxBps:          0,
		})
		return resp, nil
	}

	var finalizeOnce sync.Once
	finalize := func() {
		finalizeOnce.Do(func() {
			now := time.Now()
			durMS := max(int64(1), now.Sub(started).Milliseconds())
			tx := entry.txBytes.Load()
			rx := entry.rxBytes.Load()
			txDurMS := durMS
			if upEnd := entry.uploadEnd.Load(); upEnd > 0 {
				txDurMS = max(int64(1), time.Unix(0, upEnd).Sub(started).Milliseconds())
			}
			rt.service.finishInFlight(entry)
			errCode := ""
			if resp.StatusCode >= 400 {
				errCode = http.StatusText(resp.StatusCode)
			}
			rt.service.RecordDirect(TraceRecord{
				TimestampMS:    now.UnixMilli(),
				StartedAtMS:    started.UnixMilli(),
				RequestID:      meta.RequestID,
				Category:       meta.Category,
				Provider:       meta.Provider,
				AccountRef:     meta.AccountRef,
				SessionID:      meta.SessionID,
				Model:          meta.Model,
				Method:         req.Method,
				TargetHost:     targetHost,
				Endpoint:       meta.Endpoint,
				Transport:      meta.Transport,
				EgressMode:     meta.EgressMode,
				EgressProxy:    meta.EgressProxy,
				EgressNodeID:   meta.EgressNodeID,
				EgressNodeName: meta.EgressNodeName,
				EgressExitIP:   meta.EgressExitIP,
				EgressRegion:   meta.EgressRegion,
				HostRouteHint:  hostHint,
				StatusCode:     resp.StatusCode,
				ErrorCode:      errCode,
				DurationMS:     durMS,
				DNSMs:          dnsMS.Load(),
				TLSMs:          tlsMS.Load(),
				TTFBMs:         ttfbMS.Load(),
				TxBytes:        tx,
				RxBytes:        rx,
				TxBps:          bytesPerSecond(tx, txDurMS),
				RxBps:          bytesPerSecond(rx, durMS),
			})
		})
	}
	resp.Body = &countingReadCloser{
		rc: resp.Body,
		onRead: func(n int64) {
			entry.rxBytes.Add(n)
		},
		onDone: finalize,
	}
	return resp, nil
}

type observedFlagKey struct{}

// CloseIdleConnections forwards idle pool cleanup to the wrapped RoundTripper.
func (rt *observedRoundTripper) CloseIdleConnections() {
	if rt == nil || rt.base == nil {
		return
	}
	if closer, ok := rt.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type countingReadCloser struct {
	rc     io.ReadCloser
	onRead func(int64)
	onDone func()
	once   sync.Once
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	if n > 0 && c.onRead != nil {
		c.onRead(int64(n))
	}
	if err != nil && c.onDone != nil {
		c.once.Do(c.onDone)
	}
	return n, err
}

func (c *countingReadCloser) Close() error {
	err := c.rc.Close()
	if c.onDone != nil {
		c.once.Do(c.onDone)
	}
	return err
}

func (s *Service) resolveMeta(ctx context.Context, defaults Meta, endpoint string) Meta {
	meta := mergeMeta(defaults, MetaFromContext(ctx))
	if meta.Endpoint == "" {
		meta.Endpoint = endpoint
	}
	if meta.RequestID == "" {
		meta.RequestID = requestid.FromContext(ctx)
	}
	if meta.SessionID == "" {
		if ex := gatewaytraffic.From(ctx); ex != nil {
			meta.SessionID = ex.Session()
		}
	}
	pm := inferencegateway.AccountProxyMeta(ctx)
	if meta.Provider == "" && pm.Provider != "" {
		meta.Provider = string(pm.Provider)
	}
	if meta.AccountRef == "" && pm.AccountRef != "" {
		meta.AccountRef = pm.AccountRef
	}
	if meta.AccountRef == "" {
		if ref := accountscope.From(ctx); ref != "" {
			meta.AccountRef = ref
		}
	}
	if meta.Model == "" && pm.Model != "" {
		meta.Model = pm.Model
	}
	if info, ok := inferencegateway.AccountEgressInfoFromContext(ctx); ok {
		if meta.EgressMode == "" {
			meta.EgressMode = info.Mode
		}
		if meta.EgressProxy == "" && info.ProxyURL != "" {
			meta.EgressProxy = info.ProxyURL
		}
	}
	if dec, ok := accountegress.DecisionFromContext(ctx); ok && dec.Bound {
		if meta.EgressProxy == "" && dec.ProxyURL != "" {
			meta.EgressProxy = dec.ProxyURL
		}
		if meta.EgressMode == "" {
			if dec.Direct {
				meta.EgressMode = "direct"
			} else if dec.ProxyURL != "" {
				meta.EgressMode = "proxy"
			}
		}
	}
	if meta.EgressProxy == "" {
		if px := inferencegateway.AccountProxyURL(ctx); px != "" {
			meta.EgressProxy = px
		}
	}
	if enricher := s.currentEnricher(); enricher != nil {
		if meta.AccountRef != "" || meta.EgressProxy != "" {
			info := enricher.EnrichAccountEgress(meta.AccountRef, meta.EgressProxy)
			if meta.EgressNodeID == "" {
				meta.EgressNodeID = info.NodeID
			}
			if meta.EgressNodeName == "" {
				meta.EgressNodeName = info.NodeLabel
			}
			if meta.EgressExitIP == "" {
				meta.EgressExitIP = info.ExitIP
			}
			if meta.EgressRegion == "" {
				meta.EgressRegion = info.Region
			}
			if meta.Provider == "" && info.Provider != "" {
				meta.Provider = info.Provider
			}
		}
	}
	if meta.EgressMode == "" {
		if meta.EgressProxy != "" {
			meta.EgressMode = "proxy"
		} else {
			meta.EgressMode = "unbound"
		}
	}
	return meta
}

func isFakeIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)
}

func classifyErrorCode(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "tls handshake timeout"):
		return "tls_handshake_timeout"
	case strings.Contains(msg, "protocol_error"):
		return "http2_protocol_error"
	case strings.Contains(msg, "context canceled"):
		return "context_canceled"
	case strings.Contains(msg, "context deadline exceeded"), strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "timeout"):
		return "timeout"
	case strings.Contains(msg, "connection refused"):
		return "connection_refused"
	case strings.Contains(msg, "connection reset"):
		return "connection_reset"
	case strings.Contains(msg, "proxyconnect"):
		return "proxy_connect_failed"
	case strings.Contains(msg, "eof"):
		return "eof"
	default:
		return "transport_error"
	}
}
