// Package sqlitemutex 为 modernc.org/sqlite 安装真实的进程内互斥锁实现。
//
// 背景（2027-01-02 根因定位，经模块 go.sum 校验的官方 modernc.org/sqlite v1.42.2）：
// modernc.org/sqlite 的预生成 darwin 代码使用 -DSQLITE_MUTEX_NOOP 编译：
// _sqlite3DefaultMutex() 返回 _sqlite3NoopMutex，所有 xMutexEnter/Try/Leave 均为空操作。
// 即便传入 SQLITE_OPEN_FULLMUTEX 也不会生效，而 conn 上的 Go sync.Mutex 只在 Close/Interrupt 时加锁。
//
// POSIX fcntl 锁按“进程”归属：同一进程内的 goroutine A、goroutine B 对同一段文件锁不会互相阻塞。
// SQLite 正是依靠进程内 mutex（FpShmMutex、aLock 引用计数、db->mutex、全局 page cache / malloc 静态锁）
// 来隔离同进程多连接并发。当这些 mutex 全部是 NO-OP 时，同一进程多个 *sql.Conn（包括
// SetMaxOpenConns(4) 的主池、独立的 codexresetcredit / appstate KV 连接池）并发执行就会：
//   - 在另一 goroutine 仍持锁写 WAL 时把锁释放（同进程 fcntl 任意 F_UNLCK 即释放全进程该段锁）；
//   - 在 checkpoint / WAL 截断重写与读取并发时读到页外 EOF → SQLITE_IOERR_SHORT_READ(522)；
//   - 读到撕裂的页 1 头 → SQLITE_NOTADB(26)；
//   - 把并发覆写的 B-tree/索引页写进 WAL → 落盘的 SQLITE_CORRUPT(11)（如 codex_reset_auto 表与索引页数不符）。
//
// 本包在 sqlite3 初始化之前通过官方 sqlite3_config(SQLITE_CONFIG_MUTEX, ...) 注入基于
// Go sync.Mutex/sync.Cond 的可重入互斥锁，使同进程多连接恢复标准 SQLite 的线程安全语义。
package sqlitemutex

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

type mutexMethods struct {
	XMutexInit    uintptr
	XMutexEnd     uintptr
	XMutexAlloc   uintptr
	XMutexFree    uintptr
	XMutexEnter   uintptr
	XMutexTry     uintptr
	XMutexLeave   uintptr
	XMutexHeld    uintptr
	XMutexNotheld uintptr
}

type recursiveMutex struct {
	mu     sync.Mutex
	owner  atomic.Uintptr
	depth  int32
	static bool
}

const fastHandleSlots = 65536

var (
	staticMu     sync.Mutex
	staticByID   = make(map[int32]uintptr)

	// fastSlots 为高频锁查找提供 O(1) 无锁索引（1..fastHandleSlots-1），
	// 避免每次 sqlite3_mutex_enter/leave 走 sync.Map 哈希查找。
	slotMu       sync.Mutex
	nextSlot     uintptr = 1
	freeSlots    []uintptr
	fastSlots    [fastHandleSlots]atomic.Pointer[recursiveMutex]
	overflowByID sync.Map

	installOnce sync.Once
	installed   atomic.Bool
	installErr  error
)

func init() {
	_ = Install()
}

// Install 在 sqlite3 初始化之前注入互斥锁实现；可重复调用（幂等）。
func Install() error {
	installOnce.Do(func() {
		methods := mutexMethods{
			XMutexInit:  cFuncPointer(mutexInit),
			XMutexEnd:   cFuncPointer(mutexEnd),
			XMutexAlloc: cFuncPointer(mutexAlloc),
			XMutexFree:  cFuncPointer(mutexFree),
			XMutexEnter: cFuncPointer(mutexEnter),
			XMutexTry:   cFuncPointer(mutexTry),
			XMutexLeave: cFuncPointer(mutexLeave),
			// FxMutexHeld / FxMutexNotheld 在 release(NDEBUG) 编译下不被调用，与原生 noop 表一致置 0。
			XMutexHeld:    0,
			XMutexNotheld: 0,
		}
		tls := libc.NewTLS()
		defer tls.Close()
		bp := tls.Alloc(8)
		defer tls.Free(8)
		rc := sqlite3.Xsqlite3_config(tls, int32(sqlite3.SQLITE_CONFIG_MUTEX), libc.VaList(bp, uintptr(unsafe.Pointer(&methods))))
		runtime.KeepAlive(&methods)
		if rc != sqlite3.SQLITE_OK {
			installErr = fmt.Errorf("sqlite3_config(SQLITE_CONFIG_MUTEX) failed rc=%d", rc)
			_, _ = fmt.Fprintf(os.Stderr, "[sqlitemutex] 无法注入进程内互斥锁: %v\n", installErr)
			return
		}
		installed.Store(true)
	})
	return installErr
}

// EnsureInstalled 供进程入口断言互斥锁已安装（若初始化过晚返回明确错误，拒绝裸跑）。
func EnsureInstalled() error {
	if err := Install(); err != nil {
		return err
	}
	if !installed.Load() {
		return errors.New("sqlitemutex: mutex backend not active")
	}
	return nil
}

// Active 返回互斥锁后端是否已启用。
func Active() bool {
	return installed.Load()
}

func cFuncPointer[T any](f T) uintptr {
	// 与 modernc.org/sqlite cFuncPointer 相同的顶层函数地址提取方式；传入的是包级函数常量。
	return *(*uintptr)(unsafe.Pointer(&struct{ f T }{f}))
}

func mutexInit(tls *libc.TLS) int32 {
	return int32(sqlite3.SQLITE_OK)
}

func mutexEnd(tls *libc.TLS) int32 {
	return int32(sqlite3.SQLITE_OK)
}

func newRecursiveMutex(static bool) uintptr {
	m := &recursiveMutex{static: static}
	slotMu.Lock()
	var h uintptr
	if n := len(freeSlots); n > 0 {
		h = freeSlots[n-1]
		freeSlots = freeSlots[:n-1]
	} else if nextSlot < fastHandleSlots {
		h = nextSlot
		nextSlot++
	}
	slotMu.Unlock()
	if h > 0 && h < fastHandleSlots {
		fastSlots[h].Store(m)
		return h
	}
	// 超过 65535 个并发活跃锁的极端场景回落到指针句柄 + sync.Map。
	h = uintptr(unsafe.Pointer(m))
	if h < fastHandleSlots {
		h += fastHandleSlots
	}
	overflowByID.Store(h, m)
	return h
}

func lookup(h uintptr) *recursiveMutex {
	if h == 0 {
		return nil
	}
	if h < fastHandleSlots {
		return fastSlots[h].Load()
	}
	v, ok := overflowByID.Load(h)
	if !ok {
		return nil
	}
	m, _ := v.(*recursiveMutex)
	return m
}

func mutexAlloc(tls *libc.TLS, id int32) uintptr {
	// id == SQLITE_MUTEX_FAST(0) / SQLITE_MUTEX_RECURSIVE(1)：每次分配独立可重入锁。
	// id > SQLITE_MUTEX_RECURSIVE：SQLITE_MUTEX_STATIC_* 静态锁按 id 共享同一实例且不释放。
	if id > int32(sqlite3.SQLITE_MUTEX_RECURSIVE) {
		staticMu.Lock()
		defer staticMu.Unlock()
		if h, ok := staticByID[id]; ok {
			return h
		}
		h := newRecursiveMutex(true)
		staticByID[id] = h
		return h
	}
	return newRecursiveMutex(false)
}

func mutexFree(tls *libc.TLS, h uintptr) {
	m := lookup(h)
	if m == nil || m.static {
		return
	}
	if h > 0 && h < fastHandleSlots {
		fastSlots[h].Store(nil)
		slotMu.Lock()
		freeSlots = append(freeSlots, h)
		slotMu.Unlock()
		return
	}
	overflowByID.Delete(h)
}

func mutexEnter(tls *libc.TLS, h uintptr) {
	m := lookup(h)
	if m == nil {
		return
	}
	m.lock(ownerID(tls))
}

func mutexTry(tls *libc.TLS, h uintptr) int32 {
	m := lookup(h)
	if m == nil {
		return int32(sqlite3.SQLITE_BUSY)
	}
	if m.tryLock(ownerID(tls)) {
		return int32(sqlite3.SQLITE_OK)
	}
	return int32(sqlite3.SQLITE_BUSY)
}

func mutexLeave(tls *libc.TLS, h uintptr) {
	m := lookup(h)
	if m == nil {
		return
	}
	m.unlock(ownerID(tls))
}

// ownerID 返回当前 SQLite 调用线程的 O(1) 唯一所有权标识。
//
// modernc.org/sqlite 为每条连接分配独立的 *libc.TLS（并在每次 C ABI 调用中透传），
// 直接用其指针地址即可 O(1) 零分配识别重入者；仅在极少数 tls==nil 的边界场景回落到
// runtime.Stack 解析 goroutine ID（此前热路径每次 enter/leave 都调 runtime.Stack，
// 导致打开 aih.db 遍历模型行时单次启动被拖慢 500x~1000x 而卡死）。
func ownerID(tls *libc.TLS) uintptr {
	if tls != nil {
		return uintptr(unsafe.Pointer(tls))
	}
	gid := uintptr(currentGID())
	if gid == 0 {
		return 1
	}
	return gid
}

func (m *recursiveMutex) lock(owner uintptr) {
	if m.owner.Load() == owner {
		m.depth++
		return
	}
	if !m.mu.TryLock() {
		m.mu.Lock()
	}
	m.owner.Store(owner)
	m.depth = 1
}

func (m *recursiveMutex) tryLock(owner uintptr) bool {
	if m.owner.Load() == owner {
		m.depth++
		return true
	}
	if !m.mu.TryLock() {
		return false
	}
	m.owner.Store(owner)
	m.depth = 1
	return true
}

func (m *recursiveMutex) unlock(owner uintptr) {
	if m.owner.Load() != owner || m.depth <= 0 {
		return
	}
	m.depth--
	if m.depth == 0 {
		m.owner.Store(0)
		m.mu.Unlock()
	}
}

func currentGID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	// 首行形如 "goroutine 123 [running]:"
	line := buf[:n]
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	fields := bytes.Fields(line)
	if len(fields) >= 2 {
		v, err := strconv.ParseUint(string(fields[1]), 10, 64)
		if err == nil {
			return v
		}
	}
	return 0
}
