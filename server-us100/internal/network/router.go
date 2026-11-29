package network

import "sync"

// HandlerFunc processes a single decoded client packet on a Session.
type HandlerFunc func(s *Session, pkt Packet) error

// MiddlewareFunc wraps HandlerFunc execution (e.g., logging, panic recovery, hooks).
type MiddlewareFunc func(next HandlerFunc) HandlerFunc

type routeKey struct {
	kind byte
	id   uint16
}

// Router dispatches incoming US100 frames by (kind, id) with optional middleware
// and fallback handling.
type Router struct {
	mu          sync.RWMutex
	handlers    map[routeKey]HandlerFunc
	middlewares []MiddlewareFunc
	fallback    HandlerFunc
}

// NewRouter constructs an empty packet Router.
func NewRouter() *Router {
	return &Router{
		handlers: make(map[routeKey]HandlerFunc),
	}
}

// Use appends one or more middlewares applied in registration order around every route.
func (r *Router) Use(mw ...MiddlewareFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range mw {
		if m != nil {
			r.middlewares = append(r.middlewares, m)
		}
	}
}

// Handle registers a handler for (kind, id).
func (r *Router) Handle(kind byte, id uint16, h HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h == nil {
		delete(r.handlers, routeKey{kind: kind, id: id})
		return
	}
	r.handlers[routeKey{kind: kind, id: id}] = h
}

// HandleCmd registers a handler for client command packet id (KindCmd).
func (r *Router) HandleCmd(id uint16, h HandlerFunc) {
	r.Handle(KindCmd, id, h)
}

// SetFallback registers a fallback handler invoked when no exact route matches.
func (r *Router) SetFallback(h HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallback = h
}

// HasRoute reports whether an explicit handler is registered for (kind, id).
func (r *Router) HasRoute(kind byte, id uint16) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.handlers[routeKey{kind: kind, id: id}]
	return ok
}

// Dispatch invokes the registered handler (or fallback) wrapped in middlewares.
func (r *Router) Dispatch(s *Session, pkt Packet) (handled bool, err error) {
	r.mu.RLock()
	h, ok := r.handlers[routeKey{kind: pkt.Kind, id: pkt.ID}]
	target := h
	if !ok {
		target = r.fallback
	}
	var mws []MiddlewareFunc
	if len(r.middlewares) > 0 {
		mws = append([]MiddlewareFunc(nil), r.middlewares...)
	}
	r.mu.RUnlock()

	if target == nil {
		return false, nil
	}
	chain := target
	for i := len(mws) - 1; i >= 0; i-- {
		chain = mws[i](chain)
	}
	return ok, chain(s, pkt)
}
