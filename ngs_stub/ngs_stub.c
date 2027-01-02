// ngs_stub.c - 美服 US100 客户端 NGClient64.aes 桩模块
//
// 目的：替换 NGS（Nexon Game Security）客户端模块，使客户端离线可启动，
// 同时记录游戏对 NGS 导出函数的调用（序号 1..6），便于逐步确定接口语义。
//
// 返回值可在游戏目录的 ngs_stub.ini 中按序号配置（十六进制），默认 0。
// ord5=0: 不请求 NGS 截屏。旧版 ord5=1 会逐帧分配未被桩接管释放的图像。
// 调用日志写入游戏目录的 ngs_stub.log。
// 与韩服版差异：locale 补丁改为 en-US（0x0409 / CP1252 / OEM 437），
// 不含任何韩服 exe 专用 RVA 内存补丁（US100 的补丁点待定位后另行加入）。
#include <windows.h>
#include <imm.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <intrin.h>
#include <stdarg.h>

static FILE *g_log = NULL;
static CRITICAL_SECTION g_cs;
static ULONG64 g_ret[8];
static volatile LONG g_inited = 0;

static void plugin_host_init_cs(void);
static void plugin_host_ensure_loaded(void);
static void plugin_host_shutdown(void);
static int plugin_host_dispatch_wndproc(HWND hwnd, UINT msg, WPARAM w, LPARAM l, LRESULT *out_res);
static void plugin_host_dispatch_tick(void);
static int plugin_host_dispatch_stat_int(void *src, int idx, int *out_val);
static int plugin_host_dispatch_stat_f2(void *src, int idx, void *r8, float *out_val);
static int plugin_host_dispatch_stat_f3(void *src, int idx, unsigned a, unsigned b, float c, int d, float *out_val);

// All legacy logging sites share a bounded sink. Never close/reopen g_log while
// another callback could be using it. The launcher supplies a per-run log path.
static int bounded_log(FILE *unused, const char *format, ...)
{
    int result = 0;
    (void)unused;
    EnterCriticalSection(&g_cs);
    if (g_log != NULL && _ftelli64(g_log) < 2 * 1024 * 1024) {
        va_list args;
        va_start(args, format);
        result = vfprintf(g_log, format, args);
        va_end(args);
    }
    LeaveCriticalSection(&g_cs);
    return result;
}
#define fprintf bounded_log

static void ensure_init(void)
{
    LONG state = InterlockedCompareExchange(&g_inited, 1, 0);
    if (state != 0) {
        return;
    }
    InitializeCriticalSection(&g_cs);
    plugin_host_init_cs();
    for (int i = 0; i < 8; i++) {
        g_ret[i] = 0;
    }
    char path[MAX_PATH];
    DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
    if (n == 0 || n >= MAX_PATH) {
        return;
    }
    char *p = strrchr(path, '\\');
    if (p == NULL) {
        return;
    }
    strcpy(p + 1, "ngs_stub.ini");
    wchar_t ini_override[1024];
    DWORD ini_len = GetEnvironmentVariableW(L"US100_STUB_INI_PATH", ini_override, 1024);
    FILE *f = (ini_len > 0 && ini_len < 1024) ? _wfopen(ini_override, L"r") : fopen(path, "r");
    if (f != NULL) {
        char line[128];
        while (fgets(line, sizeof(line), f) != NULL) {
            int ord = 0;
            unsigned long long v = 0;
            if (sscanf(line, "%d=%llx", &ord, &v) == 2 && ord >= 1 && ord <= 6) {
                g_ret[ord] = (ULONG64)v;
            }
        }
        fclose(f);
    }
    strcpy(p + 1, "ngs_stub.log");
    wchar_t run_log[32768];
    DWORD run_len = GetEnvironmentVariableW(L"US100_LOG_PATH", run_log, 32768);
    g_log = (run_len > 0 && run_len < 32768) ? _wfopen(run_log, L"a") : fopen(path, "a");
}

static void log_call(int ord, void *ra, ULONG64 a1, ULONG64 a2, ULONG64 a3, ULONG64 a4)
{
    ensure_init();
    if (g_log == NULL) {
        return;
    }
    // 节流：ord5（状态轮询）/ord6（逐帧调用）只记录前 8 次，
    // 之后每 4000 次记一条汇总，避免日志无限膨胀导致内存/磁盘压力。
    static LONG g_calls[8];
    static LONG g_skipped[8];
    LONG n = InterlockedIncrement(&g_calls[ord]);
    if ((ord == 5 || ord == 6) && n > 8) {
        if ((n % 4000) != 0) {
            InterlockedIncrement(&g_skipped[ord]);
            return;
        }
        LONG skipped = InterlockedExchange(&g_skipped[ord], 0);
        EnterCriticalSection(&g_cs);
        fprintf(g_log,
                "t=%lu ord=%d [throttled] total_calls=%ld skipped=%ld "
                "rcx=%016llX rdx=%016llX r8=%016llX r9=%016llX -> %016llX\n",
                GetTickCount(), ord, n, skipped, a1, a2, a3, a4, g_ret[ord]);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
        return;
    }
    EnterCriticalSection(&g_cs);
    fprintf(g_log,
            "t=%lu ord=%d caller=%p rcx=%016llX rdx=%016llX r8=%016llX r9=%016llX "
            "-> %016llX\n",
            GetTickCount(), ord, ra, a1, a2, a3, a4, g_ret[ord]);
    fflush(g_log);
    LeaveCriticalSection(&g_cs);
}

// 弹窗旁观线程：与"hook 哪个 API"无关地关掉阻塞启动的对话框。
//
// 背景（2026-09-20）：客户端 NGS 初始化失败后由**游戏自己**弹出
// "RUN ERROR / NGS init failed..(ffffffff)"。桩只挂了 MessageBoxW/A 两个 API：
// 昨天那次会话游戏走 MessageBoxW，被 hook 直接拦掉（return 1），游戏继续到
// 渲染循环；今天同一条对话框走了别的路径（日志里没有 MessageBoxW 记录），框
// 停在屏幕上，用户点掉之后客户端以 0xC0000005 退出，等于整个启动链被卡死。
// 与其继续猜它用哪个 API，不如按标题枚举本进程窗口并把它点掉。
//
// 只处理 ini 里 dismiss= 列出的标题（默认 "RUN ERROR"），绝不碰游戏主窗口。
static volatile LONG g_watch_started = 0;
static char g_dismiss[4][64] = { "RUN ERROR", "", "", "" };

static void load_dismiss_list(void)
{
    char path[MAX_PATH];
    DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
    if (n == 0 || n >= MAX_PATH) {
        return;
    }
    char *p = strrchr(path, '\\');
    if (p == NULL) {
        return;
    }
    strcpy(p + 1, "ngs_stub.ini");
    wchar_t ini_override[1024];
    DWORD ini_len = GetEnvironmentVariableW(L"US100_STUB_INI_PATH", ini_override, 1024);
    FILE *f = (ini_len > 0 && ini_len < 1024) ? _wfopen(ini_override, L"r") : fopen(path, "r");
    if (f == NULL) {
        return;
    }
    char line[256];
    while (fgets(line, sizeof(line), f) != NULL) {
        char *value = NULL;
        if (strncmp(line, "dismiss=", 8) == 0) {
            value = line + 8;
        }
        if (value == NULL) {
            continue;
        }
        int slot = 0;
        char *cursor = value;
        while (slot < 4 && cursor != NULL && *cursor != 0) {
            char *sep = strchr(cursor, ';');
            if (sep != NULL) {
                *sep = 0;
            }
            while (*cursor == ' ' || *cursor == '\t') {
                cursor++;
            }
            char *end = cursor + strlen(cursor);
            while (end > cursor && (end[-1] == '\n' || end[-1] == '\r' || end[-1] == ' ')) {
                *--end = 0;
            }
            if (*cursor != 0) {
                strncpy(g_dismiss[slot], cursor, sizeof(g_dismiss[0]) - 1);
                g_dismiss[slot][sizeof(g_dismiss[0]) - 1] = 0;
                slot++;
            }
            cursor = (sep != NULL) ? sep + 1 : NULL;
        }
    }
    fclose(f);
}

static int title_matches(const wchar_t *title)
{
    for (int i = 0; i < 4; i++) {
        if (g_dismiss[i][0] == 0) {
            continue;
        }
        wchar_t wide[64];
        int k = 0;
        for (; g_dismiss[i][k] != 0 && k < 63; k++) {
            wide[k] = (wchar_t)(unsigned char)g_dismiss[i][k];
        }
        wide[k] = 0;
        if (_wcsicmp(title, wide) == 0) {
            return 1;
        }
    }
    return 0;
}

typedef struct {
    DWORD pid;
    int found;
} dismiss_ctx;

static BOOL CALLBACK dismiss_enum_proc(HWND hwnd, LPARAM param)
{
    dismiss_ctx *ctx = (dismiss_ctx *)param;
    DWORD owner = 0;
    GetWindowThreadProcessId(hwnd, &owner);
    if (owner != ctx->pid) {
        return TRUE;
    }
    wchar_t title[256];
    if (GetWindowTextW(hwnd, title, 256) <= 0) {
        return TRUE;
    }
    if (!title_matches(title)) {
        return TRUE;
    }
    ctx->found = 1;
    // 先按"点确定"送 IDOK；没有 OK 按钮的窗口再用 WM_CLOSE 收尾。
    PostMessageW(hwnd, WM_COMMAND, MAKEWPARAM(IDOK, BN_CLICKED), 0);
    PostMessageW(hwnd, WM_CLOSE, 0, 0);
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "dialog-dismiss: posted IDOK/WM_CLOSE to \"%ls\"\n", title);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
    return TRUE;
}

static DWORD WINAPI dismiss_thread(LPVOID unused)
{
    (void)unused;
    dismiss_ctx ctx;
    ctx.pid = GetCurrentProcessId();
    for (;;) {
        ctx.found = 0;
        EnumWindows(dismiss_enum_proc, (LPARAM)&ctx);
        Sleep(ctx.found ? 200 : 500);
    }
    return 0;
}

static void start_dismiss_watcher(void)
{
    if (InterlockedCompareExchange(&g_watch_started, 1, 0) != 0) {
        return;
    }
    load_dismiss_list();
    // 从序数调用里启动，而不是 DllMain：加载器锁里起线程是禁忌。
    HANDLE thread = CreateThread(NULL, 0, dismiss_thread, NULL, 0, NULL);
    if (thread != NULL) {
        CloseHandle(thread);
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "dialog-dismiss: watcher started (\"%s\")\n", g_dismiss[0]);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
    }
}

#define NGS_FN(n)                                                        \
    __declspec(dllexport) ULONG64 ngs_fn##n(                             \
        ULONG64 a1, ULONG64 a2, ULONG64 a3, ULONG64 a4)                  \
    {                                                                    \
        start_dismiss_watcher();                                         \
        plugin_host_ensure_loaded();                                     \
        if ((n) == 6) {                                                  \
            plugin_host_dispatch_tick();                                 \
        }                                                                \
        log_call(n, _ReturnAddress(), a1, a2, a3, a4);                   \
        return g_ret[n];                                                 \
    }

NGS_FN(1)
NGS_FN(2)
NGS_FN(3)
NGS_FN(4)
NGS_FN(5)
NGS_FN(6)

static void log_stack(const char *tag)
{
    void *frames[40];
    USHORT n = RtlCaptureStackBackTrace(0, 40, frames, NULL);
    if (g_log == NULL) {
        return;
    }
    EnterCriticalSection(&g_cs);
    fprintf(g_log, "--- stack(%s) ---\n", tag);
    for (USHORT i = 0; i < n; i++) {
        HMODULE mod = NULL;
        char name[MAX_PATH] = "?";
        if (GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                                   GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                               (LPCSTR)frames[i], &mod) &&
            mod != NULL) {
            GetModuleFileNameA(mod, name, MAX_PATH);
        }
        fprintf(g_log, "  #%d %p %s+0x%llX\n", i, frames[i], name,
                (unsigned long long)((BYTE *)frames[i] - (BYTE *)mod));
    }
    fflush(g_log);
    LeaveCriticalSection(&g_cs);
}

static void log_wide(const char *tag, const wchar_t *text)
{
    char utf8[4096];
    utf8[0] = 0;
    if (text != NULL) {
        WideCharToMultiByte(CP_UTF8, 0, text, -1, utf8, sizeof(utf8), NULL, NULL);
    }
    ensure_init();
    if (g_log == NULL) {
        return;
    }
    EnterCriticalSection(&g_cs);
    fprintf(g_log, "%s %s\n", tag, utf8);
    fflush(g_log);
    LeaveCriticalSection(&g_cs);
}

static int WINAPI hook_MessageBoxW(HWND hwnd, LPCWSTR text, LPCWSTR caption, UINT type)
{
    (void)hwnd;
    (void)type;
    log_wide("MessageBoxW text=", text);
    log_wide("MessageBoxW caption=", caption);
    log_stack("MessageBoxW");
    return 1;
}

// GetFileAttributesW 的保存/还原式 detour：记录被检查的路径后调用原函数。
static BYTE g_gfaw_orig[16];
static BYTE g_gfaw_patch[16];
static BYTE *g_gfaw_addr = NULL;
static BYTE g_ods_orig[16];
static BYTE g_ods_patch[16];
static BYTE g_ods_orig_w[16];
static BYTE g_ods_patch_w[16];
static volatile LONG g_gfaw_busy = 0;

static void log_caller(const char *tag, void *ra)
{
    HMODULE mod = NULL;
    char name[MAX_PATH] = "?";
    if (GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                               GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                           (LPCSTR)ra, &mod) &&
        mod != NULL) {
        GetModuleFileNameA(mod, name, MAX_PATH);
    }
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "    %s caller=%s+0x%llX\n", tag, name,
                (unsigned long long)((BYTE *)ra - (BYTE *)mod));
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static DWORD WINAPI hook_GetFileAttributesW(LPCWSTR path)
{
    log_wide("GetFileAttributesW path=", path);
    log_caller("GetFileAttributesW", _ReturnAddress());
    if (g_gfaw_addr == NULL) {
        return 0xFFFFFFFF;
    }
    if (InterlockedExchange(&g_gfaw_busy, 1) != 0) {
        return 0xFFFFFFFF;
    }
    DWORD old = 0;
    VirtualProtect(g_gfaw_addr, 16, PAGE_EXECUTE_READWRITE, &old);
    memcpy(g_gfaw_addr, g_gfaw_orig, 16);
    DWORD ret = ((DWORD(WINAPI *)(LPCWSTR))g_gfaw_addr)(path);
    memcpy(g_gfaw_addr, g_gfaw_patch, 12);
    VirtualProtect(g_gfaw_addr, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), g_gfaw_addr, 16);
    InterlockedExchange(&g_gfaw_busy, 0);
    return ret;
}

// msvcr100 的 _waccess/_access 钩子：记录游戏检查的原始路径。
static BYTE g_waccess_orig[16];
static BYTE g_waccess_patch[16];
static BYTE *g_waccess_addr = NULL;
static volatile LONG g_waccess_busy = 0;

static BYTE g_access_orig[16];
static BYTE g_access_patch[16];
static BYTE *g_access_addr = NULL;
static volatile LONG g_access_busy = 0;

static int __cdecl hook_waccess(const wchar_t *path, int mode)
{
    log_wide("_waccess path=", path);
    if (g_waccess_addr == NULL || InterlockedExchange(&g_waccess_busy, 1) != 0) {
        return -1;
    }
    DWORD old = 0;
    VirtualProtect(g_waccess_addr, 16, PAGE_EXECUTE_READWRITE, &old);
    memcpy(g_waccess_addr, g_waccess_orig, 16);
    int ret = ((int(__cdecl *)(const wchar_t *, int))g_waccess_addr)(path, mode);
    memcpy(g_waccess_addr, g_waccess_patch, 12);
    VirtualProtect(g_waccess_addr, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), g_waccess_addr, 16);
    InterlockedExchange(&g_waccess_busy, 0);
    return ret;
}

static int __cdecl hook_access(const char *path, int mode)
{
    if (path != NULL && g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "_access ansi path=%s\n", path);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
    if (g_access_addr == NULL || InterlockedExchange(&g_access_busy, 1) != 0) {
        return -1;
    }
    DWORD old = 0;
    VirtualProtect(g_access_addr, 16, PAGE_EXECUTE_READWRITE, &old);
    memcpy(g_access_addr, g_access_orig, 16);
    int ret = ((int(__cdecl *)(const char *, int))g_access_addr)(path, mode);
    memcpy(g_access_addr, g_access_patch, 12);
    VirtualProtect(g_access_addr, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), g_access_addr, 16);
    InterlockedExchange(&g_access_busy, 0);
    return ret;
}

static void install_crt_access_hooks(void)
{
    HMODULE m = GetModuleHandleA("msvcr100.dll");
    if (m == NULL) {
        return;
    }
    BYTE *wa = (BYTE *)GetProcAddress(m, "_waccess");
    if (wa != NULL) {
        g_waccess_addr = wa;
        memcpy(g_waccess_orig, wa, 16);
        memcpy(g_waccess_patch, wa, 16);
        g_waccess_patch[0] = 0x48;
        g_waccess_patch[1] = 0xB8;
        *(void **)(g_waccess_patch + 2) = (void *)hook_waccess;
        g_waccess_patch[10] = 0xFF;
        g_waccess_patch[11] = 0xE0;
        DWORD old = 0;
        VirtualProtect(wa, 16, PAGE_EXECUTE_READWRITE, &old);
        memcpy(wa, g_waccess_patch, 12);
        VirtualProtect(wa, 16, old, &old);
        FlushInstructionCache(GetCurrentProcess(), wa, 16);
    }
    BYTE *a = (BYTE *)GetProcAddress(m, "_access");
    if (a != NULL) {
        g_access_addr = a;
        memcpy(g_access_orig, a, 16);
        memcpy(g_access_patch, a, 16);
        g_access_patch[0] = 0x48;
        g_access_patch[1] = 0xB8;
        *(void **)(g_access_patch + 2) = (void *)hook_access;
        g_access_patch[10] = 0xFF;
        g_access_patch[11] = 0xE0;
        DWORD old = 0;
        VirtualProtect(a, 16, PAGE_EXECUTE_READWRITE, &old);
        memcpy(a, g_access_patch, 12);
        VirtualProtect(a, 16, old, &old);
        FlushInstructionCache(GetCurrentProcess(), a, 16);
    }
}

static BYTE g_gfaa_orig[16];
static BYTE g_gfaa_patch[16];
static BYTE *g_gfaa_addr = NULL;
static volatile LONG g_gfaa_busy = 0;

static DWORD WINAPI hook_GetFileAttributesA(LPCSTR path)
{
    if (path != NULL && g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "GetFileAttributesA path=%s\n", path);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
    log_caller("GetFileAttributesA", _ReturnAddress());
    if (g_gfaa_addr == NULL || InterlockedExchange(&g_gfaa_busy, 1) != 0) {
        return 0xFFFFFFFF;
    }
    DWORD old = 0;
    VirtualProtect(g_gfaa_addr, 16, PAGE_EXECUTE_READWRITE, &old);
    memcpy(g_gfaa_addr, g_gfaa_orig, 16);
    DWORD ret = ((DWORD(WINAPI *)(LPCSTR))g_gfaa_addr)(path);
    memcpy(g_gfaa_addr, g_gfaa_patch, 12);
    VirtualProtect(g_gfaa_addr, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), g_gfaa_addr, 16);
    InterlockedExchange(&g_gfaa_busy, 0);
    return ret;
}

static void install_swap_detour(BYTE *addr, void *hookfn, BYTE *orig, BYTE *patch)
{
    memcpy(orig, addr, 16);
    memcpy(patch, addr, 16);
    patch[0] = 0x48;
    patch[1] = 0xB8;
    *(void **)(patch + 2) = hookfn;
    patch[10] = 0xFF;
    patch[11] = 0xE0;
    DWORD old = 0;
    VirtualProtect(addr, 16, PAGE_EXECUTE_READWRITE, &old);
    memcpy(addr, patch, 12);
    VirtualProtect(addr, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), addr, 16);
}

static LONG g_ods_lines = 0;
static LONG g_ods_total = 0;

// The client reports packet parse failures through OutputDebugString only (the
// NOTI_START_MAP error literals), which is invisible without a debugger. This
// hook keeps the interesting lines in the stub log so a silent client failure
// can be diagnosed from the server side. Bounded: filtered and hard-capped.
static void log_ods(const char *text)
{
    if (text == NULL) {
        return;
    }
    InterlockedIncrement(&g_ods_total);
    if (g_ods_total > 4000) {
        return;
    }
    int interesting = 0;
    for (const char *p = text; *p != 0; p++) {
        if ((p[0] == 'N' && p[1] == 'O' && p[2] == 'T' && p[3] == 'I') ||
            (p[0] == 'E' && p[1] == 'R' && p[2] == 'R') ||
            (p[0] == 'e' && p[1] == 'r' && p[2] == 'r') ||
            (p[0] == 'D' && p[1] == 'U' && p[2] == 'N' && p[3] == 'G')) {
            interesting = 1;
            break;
        }
    }
    if (!interesting || g_ods_lines > 1500 || g_log == NULL) {
        return;
    }
    InterlockedIncrement(&g_ods_lines);
    EnterCriticalSection(&g_cs);
    fprintf(g_log, "[ods] %s\n", text);
    fflush(g_log);
    LeaveCriticalSection(&g_cs);
}

static void WINAPI hook_OutputDebugStringA(LPCSTR text)
{
    ensure_init();
    log_ods(text);
}

static void WINAPI hook_OutputDebugStringW(LPCWSTR text)
{
    ensure_init();
    if (text == NULL) {
        return;
    }
    char utf8[2048];
    utf8[0] = 0;
    WideCharToMultiByte(CP_UTF8, 0, text, -1, utf8, sizeof(utf8), NULL, NULL);
    log_ods(utf8);
}

static void install_ods_hook(void)
{
    HMODULE m = GetModuleHandleA("kernelbase.dll");
    if (m == NULL) {
        m = GetModuleHandleA("kernel32.dll");
    }
    if (m == NULL) {
        return;
    }
    BYTE *a = (BYTE *)GetProcAddress(m, "OutputDebugStringA");
    BYTE *w = (BYTE *)GetProcAddress(m, "OutputDebugStringW");
    if (a != NULL) {
        install_swap_detour(a, (void *)hook_OutputDebugStringA, g_ods_orig, g_ods_patch);
    }
    if (w != NULL) {
        install_swap_detour(w, (void *)hook_OutputDebugStringW, g_ods_orig_w, g_ods_patch_w);
    }
    if (g_log != NULL) {
        fprintf(g_log, "ods-hook: A=%p W=%p\n", (void *)a, (void *)w);
        fflush(g_log);
    }
}

static void install_gfaw_hook(void)
{
    HMODULE m = GetModuleHandleA("kernelbase.dll");
    if (m == NULL) {
        m = GetModuleHandleA("kernel32.dll");
    }
    if (m == NULL) {
        return;
    }
    BYTE *p = (BYTE *)GetProcAddress(m, "GetFileAttributesW");
    if (p != NULL) {
        g_gfaw_addr = p;
        install_swap_detour(p, (void *)hook_GetFileAttributesW, g_gfaw_orig, g_gfaw_patch);
    }
    BYTE *a = (BYTE *)GetProcAddress(m, "GetFileAttributesA");
    if (a != NULL) {
        g_gfaa_addr = a;
        install_swap_detour(a, (void *)hook_GetFileAttributesA, g_gfaa_orig, g_gfaa_patch);
    }
}

static int WINAPI hook_MessageBoxA(HWND hwnd, LPCSTR text, LPCSTR caption, UINT type)
{
    (void)hwnd;
    (void)type;
    ensure_init();
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "MessageBoxA text=%s caption=%s\n",
                text != NULL ? text : "", caption != NULL ? caption : "");
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
    log_stack("MessageBoxA");
    return 1;
}

static void install_jmp_hook(const char *dll, const char *name, void *hookfn)
{
    HMODULE m = GetModuleHandleA(dll);
    if (m == NULL) {
        return;
    }
    BYTE *p = (BYTE *)GetProcAddress(m, name);
    if (p == NULL) {
        return;
    }
    DWORD old = 0;
    if (!VirtualProtect(p, 14, PAGE_EXECUTE_READWRITE, &old)) {
        return;
    }
    p[0] = 0x48;
    p[1] = 0xB8;
    *(void **)(p + 2) = hookfn;
    p[10] = 0xFF;
    p[11] = 0xE0;
    VirtualProtect(p, 14, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, 14);
}

// 必须在任何调用前先把 orig 保存到 *orig_out，避免多线程竞态读到 NULL。
static int insn_len_safe_prologue(const BYTE *p)
{
    int i = 0;
    if (p[i] >= 0x40 && p[i] <= 0x4F) {
        BYTE rex = p[i++];
        // 0x40/0x41 + push r64 (50..57)
        if ((rex == 0x40 || rex == 0x41) && (p[i] >= 0x50 && p[i] <= 0x57)) {
            return 2;
        }
        BYTE op = p[i++];
        // mov reg, reg (no RIP-rel) with any REX
        if (op == 0x8B && (p[i] & 0xC0) == 0xC0) {
            return 3;
        }
        // mov r64, imm64 (48..4F B8..BF imm64)
        if ((rex & 0xF8) == 0x48 && op >= 0xB8 && op <= 0xBF) {
            return 10;
        }
        // mov [reg+disp8/32], reg / mov reg, reg / lea reg, [reg+disp8/32] (no mod=0 so no [rip+rel])
        if (op == 0x89 || op == 0x8D) {
            BYTE modrm = p[i++];
            BYTE mod = (modrm >> 6) & 3;
            BYTE rm = modrm & 7;
            if (op == 0x89 && mod == 3) {
                return 3;
            }
            if (mod == 1) {
                return (rm == 4) ? 5 : 4;
            }
            if (mod == 2) {
                return (rm == 4) ? 8 : 7;
            }
            return 0;
        }
        // sub rsp, imm8 (48 83 EC imm8)
        if (rex == 0x48 && op == 0x83 && p[i] == 0xEC) {
            return 4;
        }
        // sub rsp, imm32 (48 81 EC imm32)
        if (rex == 0x48 && op == 0x81 && p[i] == 0xEC) {
            return 7;
        }
        return 0;
    }
    if (p[0] >= 0x50 && p[0] <= 0x57) {
        return 1; // push r64
    }
    return 0;
}

static int install_x64_trampoline(const char *dll, const char *name, void *hookfn, void **orig_out, int load_if_missing)
{
    if (orig_out == NULL || *orig_out != NULL) {
        return 0;
    }
    HMODULE m = GetModuleHandleA(dll);
    if (m == NULL && load_if_missing) {
        m = LoadLibraryA(dll);
    }
    if (m == NULL) {
        return 0;
    }
    BYTE *p = (BYTE *)GetProcAddress(m, name);
    if (p == NULL) {
        return 0;
    }
    int copied = 0;
    while (copied < 12) {
        int l = insn_len_safe_prologue(p + copied);
        if (l <= 0) {
            return 0;
        }
        copied += l;
    }
    if (copied > 32) {
        return 0;
    }
    BYTE *tramp = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE);
    if (tramp == NULL) {
        return 0;
    }
    memcpy(tramp, p, (size_t)copied);
    // Use RIP-indirect jump (FF 25 00 00 00 00 <addr64>) so NO register (e.g. RAX = rsp) is clobbered!
    tramp[copied + 0] = 0xFF;
    tramp[copied + 1] = 0x25;
    memset(tramp + copied + 2, 0, 4);
    *(void **)(tramp + copied + 6) = (void *)(p + copied);
    FlushInstructionCache(GetCurrentProcess(), tramp, 64);

    *orig_out = (void *)tramp;

    DWORD old = 0;
    if (!VirtualProtect(p, (SIZE_T)copied, PAGE_EXECUTE_READWRITE, &old)) {
        *orig_out = NULL;
        VirtualFree(tramp, 0, MEM_RELEASE);
        return 0;
    }
    p[0] = 0x48;
    p[1] = 0xB8;
    *(void **)(p + 2) = hookfn;
    p[10] = 0xFF;
    p[11] = 0xE0;
    for (int k = 12; k < copied; k++) {
        p[k] = 0x90;
    }
    VirtualProtect(p, (SIZE_T)copied, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, (SIZE_T)copied);
    return 1;
}

static int is_addr_in_module(HMODULE mod, const void *addr)
{
    if (mod == NULL || addr == NULL) {
        return 0;
    }
    HMODULE owner = NULL;
    if (!GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS | GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                            (LPCSTR)addr, &owner)) {
        return 0;
    }
    return owner == mod;
}

static int install_ff25_slot_hook(const char *dll, const char *name, void *hookfn, void **orig_out, void ***slot_out, int load_if_missing)
{
    if (orig_out == NULL || *orig_out != NULL) {
        return 0;
    }
    HMODULE m = GetModuleHandleA(dll);
    if (m == NULL && load_if_missing) {
        m = LoadLibraryA(dll);
    }
    if (m == NULL) {
        return 0;
    }
    BYTE *p = (BYTE *)GetProcAddress(m, name);
    if (p == NULL || p[0] != 0xFF || p[1] != 0x25) {
        return 0;
    }
    INT32 disp = *(const INT32 *)(p + 2);
    void **slot = (void **)(p + 6 + disp);
    void *cur = *slot;
    if (cur == NULL || cur == hookfn || is_addr_in_module(m, cur)) {
        return 0;
    }
    *orig_out = cur;
    if (slot_out != NULL) {
        *slot_out = slot;
    }
    DWORD old = 0;
    if (!VirtualProtect(slot, sizeof(void *), PAGE_READWRITE, &old)) {
        *orig_out = NULL;
        if (slot_out != NULL) {
            *slot_out = NULL;
        }
        return 0;
    }
    *slot = hookfn;
    VirtualProtect(slot, sizeof(void *), old, &old);
    return 1;
}

static void rearm_ff25_slot(void **slot, void *hookfn, void **orig_out)
{
    if (slot == NULL || orig_out == NULL) {
        return;
    }
    void *cur = *slot;
    if (cur == hookfn || cur == NULL) {
        return;
    }
    HMODULE slot_mod = NULL;
    GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS | GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                       (LPCSTR)slot, &slot_mod);
    if (is_addr_in_module(slot_mod, cur)) {
        return;
    }
    EnterCriticalSection(&g_cs);
    cur = *slot;
    if (cur != hookfn && cur != NULL && !is_addr_in_module(slot_mod, cur)) {
        *orig_out = cur;
        DWORD old = 0;
        if (VirtualProtect(slot, sizeof(void *), PAGE_READWRITE, &old)) {
            *slot = hookfn;
            VirtualProtect(slot, sizeof(void *), old, &old);
        }
    }
    LeaveCriticalSection(&g_cs);
}

// ---- 客户端进程级网络隔离（net_isolate=1）----
// 仅切断游戏客户端自身对公网 IP / 域名、DNS(53) 及本机代理端口的出站联网，
// 保留 127.0.0.0/8、::1 及私有局域网与本地游戏服务端通信；不修改系统 hosts，不影响浏览器。
typedef UINT_PTR ngs_socket_t;
typedef void (WINAPI *fn_WSASetLastError)(int);
typedef int (WINAPI *fn_inet_pton)(int, const char *, void *);
typedef int (WINAPI *fn_connect)(ngs_socket_t, const void *, int);
typedef int (WINAPI *fn_WSAConnect)(ngs_socket_t, const void *, int, void *, void *, void *, void *);
typedef int (WINAPI *fn_sendto)(ngs_socket_t, const char *, int, int, const void *, int);
typedef int (WINAPI *fn_WSASendTo)(ngs_socket_t, void *, DWORD, DWORD *, DWORD, const void *, int, void *, void *);
typedef int (WINAPI *fn_getaddrinfo)(const char *, const char *, const void *, void **);
typedef int (WINAPI *fn_GetAddrInfoW)(const wchar_t *, const wchar_t *, const void *, void **);
typedef void *(WINAPI *fn_gethostbyname)(const char *);
typedef int (WINAPI *fn_GetAddrInfoExW)(PCWSTR, PCWSTR, DWORD, void *, const void *, void **, void *, void *, void *, void *);
typedef int (WINAPI *fn_GetAddrInfoExA)(PCSTR, PCSTR, DWORD, void *, const void *, void **, void *, void *, void *, void *);
typedef BOOL (WINAPI *fn_WSAConnectByNameW)(ngs_socket_t, LPWSTR, LPWSTR, DWORD *, void *, DWORD *, void *, const void *, void *);
typedef BOOL (WINAPI *fn_WSAConnectByNameA)(ngs_socket_t, LPCSTR, LPCSTR, DWORD *, void *, DWORD *, void *, const void *, void *);
typedef int (WINAPI *fn_WSAIoctl)(ngs_socket_t, DWORD, LPVOID, DWORD, LPVOID, DWORD, LPDWORD, LPVOID, LPVOID);
typedef BOOL (WINAPI *fn_ConnectEx)(ngs_socket_t, const void *, int, PVOID, DWORD, LPDWORD, LPVOID);
typedef LONG (WINAPI *fn_DnsQuery_W)(PCWSTR, WORD, DWORD, PVOID, PVOID *, PVOID *);
typedef LONG (WINAPI *fn_DnsQuery_A)(PCSTR, WORD, DWORD, PVOID, PVOID *, PVOID *);
typedef LONG (WINAPI *fn_DnsQuery_UTF8)(PCSTR, WORD, DWORD, PVOID, PVOID *, PVOID *);
typedef HRESULT (WINAPI *fn_URLDownloadToFileW)(void *, LPCWSTR, LPCWSTR, DWORD, void *);
typedef void *(WINAPI *fn_InternetConnectA)(void *, LPCSTR, WORD, LPCSTR, LPCSTR, DWORD, DWORD, ULONG_PTR);
typedef void *(WINAPI *fn_InternetConnectW)(void *, LPCWSTR, WORD, LPCWSTR, LPCWSTR, DWORD, DWORD, ULONG_PTR);
typedef void *(WINAPI *fn_InternetOpenUrlA)(void *, LPCSTR, LPCSTR, DWORD, DWORD, ULONG_PTR);
typedef void *(WINAPI *fn_InternetOpenUrlW)(void *, LPCWSTR, LPCWSTR, DWORD, DWORD, ULONG_PTR);
typedef void *(WINAPI *fn_WinHttpConnect)(void *, LPCWSTR, WORD, DWORD);
typedef HINSTANCE (WINAPI *fn_ShellExecuteA)(HWND, LPCSTR, LPCSTR, LPCSTR, LPCSTR, INT);
typedef HINSTANCE (WINAPI *fn_ShellExecuteW)(HWND, LPCWSTR, LPCWSTR, LPCWSTR, LPCWSTR, INT);
typedef BOOL (WINAPI *fn_ShellExecuteExA)(SHELLEXECUTEINFOA *);
typedef BOOL (WINAPI *fn_ShellExecuteExW)(SHELLEXECUTEINFOW *);

typedef struct _NGS_UNICODE_STRING {
    USHORT Length;
    USHORT MaximumLength;
    PWSTR Buffer;
} NGS_UNICODE_STRING;

typedef struct _NGS_LDR_DLL_LOADED_NOTIFICATION_DATA {
    ULONG Flags;
    const NGS_UNICODE_STRING *FullDllName;
    const NGS_UNICODE_STRING *BaseDllName;
    PVOID DllBase;
    ULONG SizeOfImage;
} NGS_LDR_DLL_LOADED_NOTIFICATION_DATA;

typedef VOID (CALLBACK *fn_LdrDllNotification)(ULONG, const void *, PVOID);
typedef LONG (NTAPI *fn_LdrRegisterDllNotification)(ULONG, fn_LdrDllNotification, PVOID, PVOID *);
typedef LONG (NTAPI *fn_LdrUnregisterDllNotification)(PVOID);

typedef LONG (WINAPI *fn_RegOpenKeyExA)(HKEY, LPCSTR, DWORD, REGSAM, PHKEY);
typedef LONG (WINAPI *fn_RegQueryValueExA)(HKEY, LPCSTR, LPDWORD, LPDWORD, LPBYTE, LPDWORD);
typedef LONG (WINAPI *fn_RegCloseKey)(HKEY);

static fn_WSASetLastError g_pfn_WSASetLastError = NULL;
static fn_inet_pton g_pfn_inet_pton = NULL;
static fn_connect g_orig_connect = NULL;
static fn_WSAConnect g_orig_WSAConnect = NULL;
static fn_sendto g_orig_sendto = NULL;
static fn_WSASendTo g_orig_WSASendTo = NULL;
static fn_getaddrinfo g_orig_getaddrinfo = NULL;
static fn_GetAddrInfoW g_orig_GetAddrInfoW = NULL;
static fn_gethostbyname g_orig_gethostbyname = NULL;
static fn_GetAddrInfoExW g_orig_GetAddrInfoExW = NULL;
static fn_GetAddrInfoExA g_orig_GetAddrInfoExA = NULL;
static fn_WSAConnectByNameW g_orig_WSAConnectByNameW = NULL;
static fn_WSAConnectByNameA g_orig_WSAConnectByNameA = NULL;
static fn_WSAIoctl g_orig_WSAIoctl = NULL;
static fn_ConnectEx g_orig_ConnectEx = NULL;
static fn_DnsQuery_W g_orig_DnsQuery_W = NULL;
static fn_DnsQuery_A g_orig_DnsQuery_A = NULL;
static fn_DnsQuery_UTF8 g_orig_DnsQuery_UTF8 = NULL;
static fn_URLDownloadToFileW g_orig_URLDownloadToFileW = NULL;
static fn_InternetConnectA g_orig_InternetConnectA = NULL;
static fn_InternetConnectW g_orig_InternetConnectW = NULL;
static fn_InternetOpenUrlA g_orig_InternetOpenUrlA = NULL;
static fn_InternetOpenUrlW g_orig_InternetOpenUrlW = NULL;
static fn_WinHttpConnect g_orig_WinHttpConnect = NULL;
static fn_ShellExecuteA g_orig_ShellExecuteA = NULL;
static fn_ShellExecuteW g_orig_ShellExecuteW = NULL;
static fn_ShellExecuteExA g_orig_ShellExecuteExA = NULL;
static fn_ShellExecuteExW g_orig_ShellExecuteExW = NULL;
static void **g_slot_ShellExecuteA = NULL;
static void **g_slot_ShellExecuteW = NULL;
static void **g_slot_ShellExecuteExA = NULL;
static void **g_slot_ShellExecuteExW = NULL;
static fn_LdrUnregisterDllNotification g_pfn_LdrUnregisterDllNotification = NULL;
static PVOID g_ldr_cookie = NULL;
static USHORT g_blocked_local_ports[16];
static int g_blocked_local_port_count = 0;
static LONG g_net_block_logs = 0;

static void net_log_blocked(const char *api, const char *target)
{
    LONG n = InterlockedIncrement(&g_net_block_logs);
    if (n <= 64 && g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "net-isolate: blocked %s -> %s\n", api, target != NULL ? target : "");
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void net_set_wsa_error(int err)
{
    if (g_pfn_WSASetLastError != NULL) {
        g_pfn_WSASetLastError(err);
    }
    SetLastError((DWORD)err);
}

static void net_add_blocked_port(USHORT port)
{
    if (port == 0 || g_blocked_local_port_count >= 16) {
        return;
    }
    for (int i = 0; i < g_blocked_local_port_count; i++) {
        if (g_blocked_local_ports[i] == port) {
            return;
        }
    }
    g_blocked_local_ports[g_blocked_local_port_count++] = port;
}

static void net_parse_ports_from_str(const char *s)
{
    if (s == NULL) {
        return;
    }
    int in_bracket = 0;
    for (const char *p = s; *p != 0; p++) {
        if (*p == '[') {
            in_bracket = 1;
            continue;
        }
        if (*p == ']') {
            in_bracket = 0;
            continue;
        }
        if (!in_bracket && *p == ':' && p[1] >= '0' && p[1] <= '9') {
            unsigned long val = strtoul(p + 1, NULL, 10);
            if (val >= 1 && val <= 65535) {
                net_add_blocked_port((USHORT)val);
            }
        }
    }
}

static void net_load_local_proxy_ports(void)
{
    static const char *k_env_names[] = {
        "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
        "http_proxy", "https_proxy", "all_proxy"
    };
    char buf[512];
    for (size_t i = 0; i < sizeof(k_env_names) / sizeof(k_env_names[0]); i++) {
        DWORD n = GetEnvironmentVariableA(k_env_names[i], buf, sizeof(buf));
        if (n > 0 && n < sizeof(buf)) {
            net_parse_ports_from_str(buf);
        }
    }
    HMODULE adv = GetModuleHandleA("advapi32.dll");
    if (adv == NULL) {
        adv = LoadLibraryA("advapi32.dll");
    }
    if (adv != NULL) {
        fn_RegOpenKeyExA pOpen = (fn_RegOpenKeyExA)GetProcAddress(adv, "RegOpenKeyExA");
        fn_RegQueryValueExA pQuery = (fn_RegQueryValueExA)GetProcAddress(adv, "RegQueryValueExA");
        fn_RegCloseKey pClose = (fn_RegCloseKey)GetProcAddress(adv, "RegCloseKey");
        if (pOpen != NULL && pQuery != NULL && pClose != NULL) {
            HKEY hk = NULL;
            if (pOpen(HKEY_CURRENT_USER, "Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings", 0, KEY_READ, &hk) == 0 && hk != NULL) {
                static const char *k_reg_vals[] = { "ProxyServer", "AutoConfigURL" };
                for (size_t i = 0; i < sizeof(k_reg_vals) / sizeof(k_reg_vals[0]); i++) {
                    DWORD type = 0;
                    DWORD cb = (DWORD)(sizeof(buf) - 1);
                    if (pQuery(hk, k_reg_vals[i], NULL, &type, (LPBYTE)buf, &cb) == 0 &&
                        (type == REG_SZ || type == REG_EXPAND_SZ) && cb > 0) {
                        buf[cb] = 0;
                        net_parse_ports_from_str(buf);
                    }
                }
                pClose(hk);
            }
        }
    }
    if (g_blocked_local_port_count > 0 && g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "net-isolate: blocking local DNS(53) and proxy port(s):");
        for (int i = 0; i < g_blocked_local_port_count; i++) {
            fprintf(g_log, " %u", (unsigned)g_blocked_local_ports[i]);
        }
        fprintf(g_log, "\n");
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static int net_is_blocked_local_port(USHORT port)
{
    if (port == 53) {
        return 1;
    }
    for (int i = 0; i < g_blocked_local_port_count; i++) {
        if (g_blocked_local_ports[i] == port) {
            return 1;
        }
    }
    return 0;
}

static int net_is_allowed_v4(const BYTE ip[4])
{
    if (ip[0] == 0 || ip[0] == 10 || ip[0] == 127) {
        return 1;
    }
    if (ip[0] == 169 && ip[1] == 254) {
        return 1;
    }
    if (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) {
        return 1;
    }
    if (ip[0] == 192 && ip[1] == 168) {
        return 1;
    }
    return 0;
}

static int net_is_allowed_v6(const BYTE ip[16])
{
    int all_zero = 1;
    int loop_tail = 1;
    for (int i = 0; i < 15; i++) {
        if (ip[i] != 0) {
            all_zero = 0;
            loop_tail = 0;
            break;
        }
    }
    if (all_zero && ip[15] == 0) {
        return 1; // ::
    }
    if (loop_tail && ip[15] == 1) {
        return 1; // ::1
    }
    if ((ip[0] & 0xFE) == 0xFC) {
        return 1; // fc00::/7
    }
    if (ip[0] == 0xFE && (ip[1] & 0xC0) == 0x80) {
        return 1; // fe80::/10
    }
    int v4mapped = 1;
    for (int i = 0; i < 10; i++) {
        if (ip[i] != 0) {
            v4mapped = 0;
            break;
        }
    }
    if (v4mapped && ip[10] == 0xFF && ip[11] == 0xFF) {
        return net_is_allowed_v4(ip + 12);
    }
    return 0;
}

static int net_is_allowed_sockaddr(const void *sa, int len, char *desc, size_t desc_cap)
{
    if (desc != NULL && desc_cap > 0) {
        desc[0] = 0;
    }
    if (sa == NULL || len < 2) {
        return 1;
    }
    const BYTE *b = (const BYTE *)sa;
    USHORT fam = *(const USHORT *)b;
    if (fam == 2) { // AF_INET
        if (len < 8) {
            return 1;
        }
        USHORT port = (USHORT)((b[2] << 8) | b[3]);
        if (desc != NULL && desc_cap > 0) {
            _snprintf(desc, desc_cap, "%u.%u.%u.%u:%u", b[4], b[5], b[6], b[7], (unsigned)port);
            desc[desc_cap - 1] = 0;
        }
        if (net_is_blocked_local_port(port)) {
            return 0;
        }
        return net_is_allowed_v4(b + 4);
    }
    if (fam == 23) { // AF_INET6
        if (len < 24) {
            return 1;
        }
        USHORT port = (USHORT)((b[2] << 8) | b[3]);
        const BYTE *ip6 = b + 8;
        if (desc != NULL && desc_cap > 0) {
            _snprintf(desc, desc_cap, "[%02x%02x:%02x%02x:...:%02x%02x]:%u",
                      ip6[0], ip6[1], ip6[2], ip6[3], ip6[14], ip6[15], (unsigned)port);
            desc[desc_cap - 1] = 0;
        }
        if (net_is_blocked_local_port(port)) {
            return 0;
        }
        return net_is_allowed_v6(ip6);
    }
    return 1;
}

static int net_is_allowed_host_a(const char *host)
{
    if (host == NULL || host[0] == 0) {
        return 1;
    }
    char clean[256];
    size_t n = strlen(host);
    if (n >= sizeof(clean)) {
        return 0;
    }
    memcpy(clean, host, n + 1);
    if (clean[0] == '[' && n >= 2 && clean[n - 1] == ']') {
        memmove(clean, clean + 1, n - 2);
        clean[n - 2] = 0;
    }
    if (_stricmp(clean, "localhost") == 0) {
        return 1;
    }
    if (g_pfn_inet_pton != NULL) {
        BYTE addr4[4];
        if (g_pfn_inet_pton(2, clean, addr4) == 1) {
            return net_is_allowed_v4(addr4);
        }
        BYTE addr6[16];
        if (g_pfn_inet_pton(23, clean, addr6) == 1) {
            return net_is_allowed_v6(addr6);
        }
    }
    if (strchr(clean, '.') == NULL && strchr(clean, ':') == NULL) {
        return 1; // single-label LAN hostname
    }
    size_t clen = strlen(clean);
    if (clen >= 6 && _stricmp(clean + clen - 6, ".local") == 0) {
        return 1;
    }
    return 0;
}

static int net_is_allowed_host_w(const wchar_t *whost)
{
    if (whost == NULL || whost[0] == 0) {
        return 1;
    }
    char buf[256];
    int n = WideCharToMultiByte(CP_UTF8, 0, whost, -1, buf, sizeof(buf), NULL, NULL);
    if (n <= 0) {
        return 0;
    }
    return net_is_allowed_host_a(buf);
}

static int net_is_allowed_url_a(const char *url)
{
    if (url == NULL || url[0] == 0) {
        return 1;
    }
    const char *sep = strstr(url, "://");
    if (sep == NULL) {
        return 1;
    }
    size_t slen = (size_t)(sep - url);
    if (!((slen == 4 && _strnicmp(url, "http", 4) == 0) ||
          (slen == 5 && _strnicmp(url, "https", 5) == 0) ||
          (slen == 3 && _strnicmp(url, "ftp", 3) == 0) ||
          (slen == 2 && _strnicmp(url, "ws", 2) == 0) ||
          (slen == 3 && _strnicmp(url, "wss", 3) == 0))) {
        return 1;
    }
    const char *p = sep + 3;
    const char *end = p;
    while (*end != 0 && *end != '/' && *end != '?' && *end != '#') {
        end++;
    }
    const char *at = memchr(p, '@', (size_t)(end - p));
    if (at != NULL) {
        p = at + 1;
    }
    char host[256];
    size_t hlen = (size_t)(end - p);
    if (hlen == 0 || hlen >= sizeof(host)) {
        return 0;
    }
    memcpy(host, p, hlen);
    host[hlen] = 0;
    if (host[0] == '[') {
        char *rb = strchr(host, ']');
        if (rb != NULL) {
            if (rb[1] == ':') {
                unsigned long port = strtoul(rb + 2, NULL, 10);
                if (port >= 1 && port <= 65535 && net_is_blocked_local_port((USHORT)port)) {
                    return 0;
                }
            }
            rb[1] = 0;
        }
    } else {
        char *colon = strchr(host, ':');
        if (colon != NULL) {
            unsigned long port = strtoul(colon + 1, NULL, 10);
            if (port >= 1 && port <= 65535 && net_is_blocked_local_port((USHORT)port)) {
                return 0;
            }
            *colon = 0;
        }
    }
    return net_is_allowed_host_a(host);
}

static int net_is_allowed_url_w(const wchar_t *wurl)
{
    if (wurl == NULL || wurl[0] == 0) {
        return 1;
    }
    char buf[512];
    int n = WideCharToMultiByte(CP_UTF8, 0, wurl, -1, buf, sizeof(buf), NULL, NULL);
    if (n <= 0) {
        return 0;
    }
    return net_is_allowed_url_a(buf);
}

static int net_str_icontains(const char *hay, const char *needle)
{
    if (hay == NULL || needle == NULL || needle[0] == 0) {
        return 0;
    }
    size_t nlen = strlen(needle);
    for (const char *p = hay; *p != 0; p++) {
        if (_strnicmp(p, needle, nlen) == 0) {
            return 1;
        }
    }
    return 0;
}

static int net_is_blocked_shell_str_a(const char *s)
{
    if (s == NULL || s[0] == 0) {
        return 0;
    }
    if (net_str_icontains(s, "neoplelauncher") ||
        net_str_icontains(s, "launcherupdator") ||
        net_str_icontains(s, "awesomium_process") ||
        net_str_icontains(s, "cef.exe")) {
        return 1;
    }
    for (const char *p = s; *p != 0; p++) {
        const char *sep = strstr(p, "://");
        if (sep == NULL) {
            break;
        }
        const char *scheme = sep;
        while (scheme > p && ((scheme[-1] >= 'a' && scheme[-1] <= 'z') || (scheme[-1] >= 'A' && scheme[-1] <= 'Z'))) {
            scheme--;
        }
        char urlbuf[512];
        const char *end = sep + 3;
        while (*end != 0 && *end != ' ' && *end != '\t' && *end != '"' && *end != '\'') {
            end++;
        }
        size_t ulen = (size_t)(end - scheme);
        if (ulen >= sizeof(urlbuf)) {
            ulen = sizeof(urlbuf) - 1;
        }
        memcpy(urlbuf, scheme, ulen);
        urlbuf[ulen] = 0;
        if (!net_is_allowed_url_a(urlbuf)) {
            return 1;
        }
        p = sep + 2;
    }
    return 0;
}

static int net_is_blocked_shell_str_w(const wchar_t *ws)
{
    if (ws == NULL || ws[0] == 0) {
        return 0;
    }
    char buf[512];
    int n = WideCharToMultiByte(CP_UTF8, 0, ws, -1, buf, sizeof(buf), NULL, NULL);
    if (n <= 0) {
        return 0;
    }
    return net_is_blocked_shell_str_a(buf);
}

static int WINAPI hook_connect(ngs_socket_t s, const void *name, int namelen)
{
    char desc[96];
    if (!net_is_allowed_sockaddr(name, namelen, desc, sizeof(desc))) {
        net_log_blocked("connect", desc);
        net_set_wsa_error(10013); // WSAEACCES
        return -1;
    }
    return g_orig_connect(s, name, namelen);
}

static int WINAPI hook_WSAConnect(ngs_socket_t s, const void *name, int namelen, void *c, void *d, void *e, void *f)
{
    char desc[96];
    if (!net_is_allowed_sockaddr(name, namelen, desc, sizeof(desc))) {
        net_log_blocked("WSAConnect", desc);
        net_set_wsa_error(10013);
        return -1;
    }
    return g_orig_WSAConnect(s, name, namelen, c, d, e, f);
}

static int WINAPI hook_sendto(ngs_socket_t s, const char *buf, int len, int flags, const void *to, int tolen)
{
    char desc[96];
    if (to != NULL && !net_is_allowed_sockaddr(to, tolen, desc, sizeof(desc))) {
        net_log_blocked("sendto", desc);
        net_set_wsa_error(10013);
        return -1;
    }
    return g_orig_sendto(s, buf, len, flags, to, tolen);
}

static int WINAPI hook_WSASendTo(ngs_socket_t s, void *b, DWORD c, DWORD *d, DWORD fl, const void *to, int tolen, void *ov, void *cr)
{
    char desc[96];
    if (to != NULL && !net_is_allowed_sockaddr(to, tolen, desc, sizeof(desc))) {
        net_log_blocked("WSASendTo", desc);
        net_set_wsa_error(10013);
        return -1;
    }
    return g_orig_WSASendTo(s, b, c, d, fl, to, tolen, ov, cr);
}

static BOOL WINAPI hook_ConnectEx(ngs_socket_t s, const void *name, int namelen, PVOID lpSendBuffer, DWORD dwSendDataLength, LPDWORD lpdwBytesSent, LPVOID lpOverlapped)
{
    char desc[96];
    if (!net_is_allowed_sockaddr(name, namelen, desc, sizeof(desc))) {
        net_log_blocked("ConnectEx", desc);
        net_set_wsa_error(10013);
        return FALSE;
    }
    return g_orig_ConnectEx(s, name, namelen, lpSendBuffer, dwSendDataLength, lpdwBytesSent, lpOverlapped);
}

static int WINAPI hook_WSAIoctl(ngs_socket_t s, DWORD code, LPVOID inbuf, DWORD inlen, LPVOID outbuf, DWORD outlen, LPDWORD retbytes, LPVOID ov, LPVOID cr)
{
    static const BYTE k_wsaid_connectex[16] = {
        0xB9, 0x07, 0xA2, 0x25, 0xF3, 0xDD, 0x60, 0x46,
        0x8E, 0xE9, 0x76, 0xE5, 0x8C, 0x74, 0x06, 0x3E
    };
    int ret = g_orig_WSAIoctl(s, code, inbuf, inlen, outbuf, outlen, retbytes, ov, cr);
    if (ret == 0 && code == 0xC8000006u && inbuf != NULL && inlen >= 16 &&
        memcmp(inbuf, k_wsaid_connectex, 16) == 0 &&
        outbuf != NULL && outlen >= (DWORD)sizeof(void *)) {
        void *orig = *(void **)outbuf;
        if (orig != NULL && orig != (void *)hook_ConnectEx) {
            InterlockedCompareExchangePointer((volatile PVOID *)&g_orig_ConnectEx, orig, NULL);
            *(void **)outbuf = (void *)hook_ConnectEx;
        }
    }
    return ret;
}

static int WINAPI hook_getaddrinfo(const char *node, const char *service, const void *hints, void **res)
{
    if (!net_is_allowed_host_a(node)) {
        net_log_blocked("getaddrinfo", node);
        if (res != NULL) {
            *res = NULL;
        }
        net_set_wsa_error(11001); // WSAHOST_NOT_FOUND
        return 11001;
    }
    return g_orig_getaddrinfo(node, service, hints, res);
}

static int WINAPI hook_GetAddrInfoW(const wchar_t *node, const wchar_t *service, const void *hints, void **res)
{
    if (!net_is_allowed_host_w(node)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, node, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("GetAddrInfoW", buf);
        if (res != NULL) {
            *res = NULL;
        }
        net_set_wsa_error(11001);
        return 11001;
    }
    return g_orig_GetAddrInfoW(node, service, hints, res);
}

static int WINAPI hook_GetAddrInfoExW(PCWSTR name, PCWSTR svc, DWORD ns, void *nsp, const void *hints, void **res, void *to, void *ov, void *comp, void *handle)
{
    if (!net_is_allowed_host_w(name)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, name, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("GetAddrInfoExW", buf);
        if (res != NULL) {
            *res = NULL;
        }
        net_set_wsa_error(11001);
        return 11001;
    }
    return g_orig_GetAddrInfoExW(name, svc, ns, nsp, hints, res, to, ov, comp, handle);
}

static int WINAPI hook_GetAddrInfoExA(PCSTR name, PCSTR svc, DWORD ns, void *nsp, const void *hints, void **res, void *to, void *ov, void *comp, void *handle)
{
    if (!net_is_allowed_host_a(name)) {
        net_log_blocked("GetAddrInfoExA", name);
        if (res != NULL) {
            *res = NULL;
        }
        net_set_wsa_error(11001);
        return 11001;
    }
    return g_orig_GetAddrInfoExA(name, svc, ns, nsp, hints, res, to, ov, comp, handle);
}

static void *WINAPI hook_gethostbyname(const char *name)
{
    if (!net_is_allowed_host_a(name)) {
        net_log_blocked("gethostbyname", name);
        net_set_wsa_error(11001);
        return NULL;
    }
    return g_orig_gethostbyname(name);
}

static BOOL WINAPI hook_WSAConnectByNameW(ngs_socket_t s, LPWSTR node, LPWSTR svc, DWORD *ll, void *la, DWORD *rl, void *ra, const void *to, void *res)
{
    if (!net_is_allowed_host_w(node)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, node, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("WSAConnectByNameW", buf);
        net_set_wsa_error(10013);
        return FALSE;
    }
    return g_orig_WSAConnectByNameW(s, node, svc, ll, la, rl, ra, to, res);
}

static BOOL WINAPI hook_WSAConnectByNameA(ngs_socket_t s, LPCSTR node, LPCSTR svc, DWORD *ll, void *la, DWORD *rl, void *ra, const void *to, void *res)
{
    if (!net_is_allowed_host_a(node)) {
        net_log_blocked("WSAConnectByNameA", node);
        net_set_wsa_error(10013);
        return FALSE;
    }
    return g_orig_WSAConnectByNameA(s, node, svc, ll, la, rl, ra, to, res);
}

static LONG WINAPI hook_DnsQuery_W(PCWSTR name, WORD type, DWORD opts, PVOID extra, PVOID *res, PVOID *rsv)
{
    if (!net_is_allowed_host_w(name)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, name, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("DnsQuery_W", buf);
        if (res != NULL) {
            *res = NULL;
        }
        return 9003; // DNS_ERROR_RCODE_NAME_ERROR
    }
    return g_orig_DnsQuery_W(name, type, opts, extra, res, rsv);
}

static LONG WINAPI hook_DnsQuery_A(PCSTR name, WORD type, DWORD opts, PVOID extra, PVOID *res, PVOID *rsv)
{
    if (!net_is_allowed_host_a(name)) {
        net_log_blocked("DnsQuery_A", name);
        if (res != NULL) {
            *res = NULL;
        }
        return 9003;
    }
    return g_orig_DnsQuery_A(name, type, opts, extra, res, rsv);
}

static LONG WINAPI hook_DnsQuery_UTF8(PCSTR name, WORD type, DWORD opts, PVOID extra, PVOID *res, PVOID *rsv)
{
    if (!net_is_allowed_host_a(name)) {
        net_log_blocked("DnsQuery_UTF8", name);
        if (res != NULL) {
            *res = NULL;
        }
        return 9003;
    }
    return g_orig_DnsQuery_UTF8(name, type, opts, extra, res, rsv);
}

static HRESULT WINAPI hook_URLDownloadToFileW(void *c, LPCWSTR url, LPCWSTR file, DWORD r, void *cb)
{
    if (!net_is_allowed_url_w(url)) {
        char buf[512];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, url, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("URLDownloadToFileW", buf);
        return E_ACCESSDENIED;
    }
    return g_orig_URLDownloadToFileW(c, url, file, r, cb);
}

static void *WINAPI hook_InternetConnectA(void *h, LPCSTR srv, WORD p, LPCSTR u, LPCSTR pw, DWORD s, DWORD fl, ULONG_PTR ctx)
{
    if (net_is_blocked_local_port(p) || !net_is_allowed_host_a(srv)) {
        net_log_blocked("InternetConnectA", srv);
        SetLastError(ERROR_ACCESS_DENIED);
        return NULL;
    }
    return g_orig_InternetConnectA(h, srv, p, u, pw, s, fl, ctx);
}

static void *WINAPI hook_InternetConnectW(void *h, LPCWSTR srv, WORD p, LPCWSTR u, LPCWSTR pw, DWORD s, DWORD fl, ULONG_PTR ctx)
{
    if (net_is_blocked_local_port(p) || !net_is_allowed_host_w(srv)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, srv, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("InternetConnectW", buf);
        SetLastError(ERROR_ACCESS_DENIED);
        return NULL;
    }
    return g_orig_InternetConnectW(h, srv, p, u, pw, s, fl, ctx);
}

static void *WINAPI hook_InternetOpenUrlA(void *h, LPCSTR url, LPCSTR hdr, DWORD hlen, DWORD fl, ULONG_PTR ctx)
{
    if (!net_is_allowed_url_a(url)) {
        net_log_blocked("InternetOpenUrlA", url);
        SetLastError(ERROR_ACCESS_DENIED);
        return NULL;
    }
    return g_orig_InternetOpenUrlA(h, url, hdr, hlen, fl, ctx);
}

static void *WINAPI hook_InternetOpenUrlW(void *h, LPCWSTR url, LPCWSTR hdr, DWORD hlen, DWORD fl, ULONG_PTR ctx)
{
    if (!net_is_allowed_url_w(url)) {
        char buf[512];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, url, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("InternetOpenUrlW", buf);
        SetLastError(ERROR_ACCESS_DENIED);
        return NULL;
    }
    return g_orig_InternetOpenUrlW(h, url, hdr, hlen, fl, ctx);
}

static void *WINAPI hook_WinHttpConnect(void *h, LPCWSTR srv, WORD p, DWORD r)
{
    if (net_is_blocked_local_port(p) || !net_is_allowed_host_w(srv)) {
        char buf[256];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, srv, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("WinHttpConnect", buf);
        SetLastError(ERROR_ACCESS_DENIED);
        return NULL;
    }
    return g_orig_WinHttpConnect(h, srv, p, r);
}

static HINSTANCE WINAPI hook_ShellExecuteA(HWND hwnd, LPCSTR op, LPCSTR file, LPCSTR params, LPCSTR dir, INT show)
{
    if (net_is_blocked_shell_str_a(file) || net_is_blocked_shell_str_a(params)) {
        net_log_blocked("ShellExecuteA", file != NULL ? file : params);
        SetLastError(ERROR_ACCESS_DENIED);
        return (HINSTANCE)5;
    }
    fn_ShellExecuteA fn = g_orig_ShellExecuteA;
    if (fn == NULL || fn == hook_ShellExecuteA) {
        SetLastError(ERROR_PROC_NOT_FOUND);
        return (HINSTANCE)5;
    }
    HINSTANCE res = fn(hwnd, op, file, params, dir, show);
    if (g_slot_ShellExecuteA != NULL) {
        rearm_ff25_slot(g_slot_ShellExecuteA, (void *)hook_ShellExecuteA, (void **)&g_orig_ShellExecuteA);
    }
    return res;
}

static HINSTANCE WINAPI hook_ShellExecuteW(HWND hwnd, LPCWSTR op, LPCWSTR file, LPCWSTR params, LPCWSTR dir, INT show)
{
    if (net_is_blocked_shell_str_w(file) || net_is_blocked_shell_str_w(params)) {
        char buf[512];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, file != NULL ? file : params, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("ShellExecuteW", buf);
        SetLastError(ERROR_ACCESS_DENIED);
        return (HINSTANCE)5;
    }
    fn_ShellExecuteW fn = g_orig_ShellExecuteW;
    if (fn == NULL || fn == hook_ShellExecuteW) {
        SetLastError(ERROR_PROC_NOT_FOUND);
        return (HINSTANCE)5;
    }
    HINSTANCE res = fn(hwnd, op, file, params, dir, show);
    if (g_slot_ShellExecuteW != NULL) {
        rearm_ff25_slot(g_slot_ShellExecuteW, (void *)hook_ShellExecuteW, (void **)&g_orig_ShellExecuteW);
    }
    return res;
}

static BOOL WINAPI hook_ShellExecuteExA(SHELLEXECUTEINFOA *info)
{
    if (info != NULL && (net_is_blocked_shell_str_a(info->lpFile) || net_is_blocked_shell_str_a(info->lpParameters))) {
        net_log_blocked("ShellExecuteExA", info->lpFile != NULL ? info->lpFile : info->lpParameters);
        SetLastError(ERROR_ACCESS_DENIED);
        return FALSE;
    }
    fn_ShellExecuteExA fn = g_orig_ShellExecuteExA;
    if (fn == NULL || fn == hook_ShellExecuteExA) {
        SetLastError(ERROR_PROC_NOT_FOUND);
        return FALSE;
    }
    BOOL res = fn(info);
    if (g_slot_ShellExecuteExA != NULL) {
        rearm_ff25_slot(g_slot_ShellExecuteExA, (void *)hook_ShellExecuteExA, (void **)&g_orig_ShellExecuteExA);
    }
    return res;
}

static BOOL WINAPI hook_ShellExecuteExW(SHELLEXECUTEINFOW *info)
{
    if (info != NULL && (net_is_blocked_shell_str_w(info->lpFile) || net_is_blocked_shell_str_w(info->lpParameters))) {
        char buf[512];
        buf[0] = 0;
        WideCharToMultiByte(CP_UTF8, 0, info->lpFile != NULL ? info->lpFile : info->lpParameters, -1, buf, sizeof(buf), NULL, NULL);
        net_log_blocked("ShellExecuteExW", buf);
        SetLastError(ERROR_ACCESS_DENIED);
        return FALSE;
    }
    fn_ShellExecuteExW fn = g_orig_ShellExecuteExW;
    if (fn == NULL || fn == hook_ShellExecuteExW) {
        SetLastError(ERROR_PROC_NOT_FOUND);
        return FALSE;
    }
    BOOL res = fn(info);
    if (g_slot_ShellExecuteExW != NULL) {
        rearm_ff25_slot(g_slot_ShellExecuteExW, (void *)hook_ShellExecuteExW, (void **)&g_orig_ShellExecuteExW);
    }
    return res;
}

static int hook_net_ws2(int load_if_missing)
{
    HMODULE ws2 = GetModuleHandleA("ws2_32.dll");
    if (ws2 == NULL && load_if_missing) {
        ws2 = LoadLibraryA("ws2_32.dll");
    }
    if (ws2 != NULL) {
        if (g_pfn_WSASetLastError == NULL) {
            g_pfn_WSASetLastError = (fn_WSASetLastError)GetProcAddress(ws2, "WSASetLastError");
        }
        if (g_pfn_inet_pton == NULL) {
            g_pfn_inet_pton = (fn_inet_pton)GetProcAddress(ws2, "inet_pton");
        }
    }
    int n = 0;
    n += install_x64_trampoline("ws2_32.dll", "connect", (void *)hook_connect, (void **)&g_orig_connect, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "WSAConnect", (void *)hook_WSAConnect, (void **)&g_orig_WSAConnect, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "sendto", (void *)hook_sendto, (void **)&g_orig_sendto, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "WSASendTo", (void *)hook_WSASendTo, (void **)&g_orig_WSASendTo, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "WSAIoctl", (void *)hook_WSAIoctl, (void **)&g_orig_WSAIoctl, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "getaddrinfo", (void *)hook_getaddrinfo, (void **)&g_orig_getaddrinfo, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "GetAddrInfoW", (void *)hook_GetAddrInfoW, (void **)&g_orig_GetAddrInfoW, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "GetAddrInfoExW", (void *)hook_GetAddrInfoExW, (void **)&g_orig_GetAddrInfoExW, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "GetAddrInfoExA", (void *)hook_GetAddrInfoExA, (void **)&g_orig_GetAddrInfoExA, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "gethostbyname", (void *)hook_gethostbyname, (void **)&g_orig_gethostbyname, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "WSAConnectByNameW", (void *)hook_WSAConnectByNameW, (void **)&g_orig_WSAConnectByNameW, load_if_missing);
    n += install_x64_trampoline("ws2_32.dll", "WSAConnectByNameA", (void *)hook_WSAConnectByNameA, (void **)&g_orig_WSAConnectByNameA, load_if_missing);
    return n;
}

static int hook_net_urlmon(void)
{
    return install_x64_trampoline("urlmon.dll", "URLDownloadToFileW", (void *)hook_URLDownloadToFileW, (void **)&g_orig_URLDownloadToFileW, 0);
}

static int hook_net_wininet(void)
{
    int n = 0;
    n += install_x64_trampoline("wininet.dll", "InternetConnectA", (void *)hook_InternetConnectA, (void **)&g_orig_InternetConnectA, 0);
    n += install_x64_trampoline("wininet.dll", "InternetConnectW", (void *)hook_InternetConnectW, (void **)&g_orig_InternetConnectW, 0);
    n += install_x64_trampoline("wininet.dll", "InternetOpenUrlA", (void *)hook_InternetOpenUrlA, (void **)&g_orig_InternetOpenUrlA, 0);
    n += install_x64_trampoline("wininet.dll", "InternetOpenUrlW", (void *)hook_InternetOpenUrlW, (void **)&g_orig_InternetOpenUrlW, 0);
    return n;
}

static int hook_net_winhttp(void)
{
    return install_x64_trampoline("winhttp.dll", "WinHttpConnect", (void *)hook_WinHttpConnect, (void **)&g_orig_WinHttpConnect, 0);
}

static int hook_net_dnsapi(void)
{
    int n = 0;
    n += install_x64_trampoline("dnsapi.dll", "DnsQuery_W", (void *)hook_DnsQuery_W, (void **)&g_orig_DnsQuery_W, 0);
    n += install_x64_trampoline("dnsapi.dll", "DnsQuery_A", (void *)hook_DnsQuery_A, (void **)&g_orig_DnsQuery_A, 0);
    n += install_x64_trampoline("dnsapi.dll", "DnsQuery_UTF8", (void *)hook_DnsQuery_UTF8, (void **)&g_orig_DnsQuery_UTF8, 0);
    return n;
}

static int hook_shell_api(const char *name, void *hookfn, void **orig_out, void ***slot_out)
{
    int n = install_x64_trampoline("windows.storage.dll", name, hookfn, orig_out, 0);
    if (n == 0 && orig_out != NULL && *orig_out == NULL) {
        n = install_ff25_slot_hook("shell32.dll", name, hookfn, orig_out, slot_out, 0);
    }
    if (n == 0 && orig_out != NULL && *orig_out == NULL) {
        n = install_x64_trampoline("shell32.dll", name, hookfn, orig_out, 0);
    }
    return n;
}

static int hook_net_shell32(void)
{
    int n = 0;
    n += hook_shell_api("ShellExecuteA", (void *)hook_ShellExecuteA, (void **)&g_orig_ShellExecuteA, &g_slot_ShellExecuteA);
    n += hook_shell_api("ShellExecuteW", (void *)hook_ShellExecuteW, (void **)&g_orig_ShellExecuteW, &g_slot_ShellExecuteW);
    n += hook_shell_api("ShellExecuteExA", (void *)hook_ShellExecuteExA, (void **)&g_orig_ShellExecuteExA, &g_slot_ShellExecuteExA);
    n += hook_shell_api("ShellExecuteExW", (void *)hook_ShellExecuteExW, (void **)&g_orig_ShellExecuteExW, &g_slot_ShellExecuteExW);
    return n;
}

static VOID CALLBACK on_ldr_dll_notification(ULONG reason, const void *notification_data, PVOID ctx)
{
    (void)ctx;
    if (reason != 1 || notification_data == NULL) {
        return;
    }
    const NGS_LDR_DLL_LOADED_NOTIFICATION_DATA *info = (const NGS_LDR_DLL_LOADED_NOTIFICATION_DATA *)notification_data;
    if (info->BaseDllName == NULL || info->BaseDllName->Buffer == NULL || info->BaseDllName->Length == 0) {
        return;
    }
    wchar_t base[64];
    size_t wlen = info->BaseDllName->Length / sizeof(wchar_t);
    if (wlen >= 64) {
        wlen = 63;
    }
    memcpy(base, info->BaseDllName->Buffer, wlen * sizeof(wchar_t));
    base[wlen] = 0;

    int added = 0;
    const char *tag = NULL;
    if (_wcsicmp(base, L"urlmon.dll") == 0) {
        added = hook_net_urlmon();
        tag = "urlmon.dll";
    } else if (_wcsicmp(base, L"wininet.dll") == 0) {
        added = hook_net_wininet();
        tag = "wininet.dll";
    } else if (_wcsicmp(base, L"winhttp.dll") == 0) {
        added = hook_net_winhttp();
        tag = "winhttp.dll";
    } else if (_wcsicmp(base, L"dnsapi.dll") == 0) {
        added = hook_net_dnsapi();
        tag = "dnsapi.dll";
    } else if (_wcsicmp(base, L"shell32.dll") == 0) {
        added = hook_net_shell32();
        tag = "shell32.dll";
    } else if (_wcsicmp(base, L"windows.storage.dll") == 0) {
        added = hook_net_shell32();
        tag = "windows.storage.dll";
    }
    if (added > 0 && g_log != NULL && tag != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "net-isolate: late-hooked %s (+%d hooks)\n", tag, added);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void install_net_isolation_hooks(void)
{
    net_load_local_proxy_ports();
    int installed = 0;
    installed += hook_net_ws2(1);
    installed += hook_net_urlmon();
    installed += hook_net_wininet();
    installed += hook_net_winhttp();
    installed += hook_net_dnsapi();
    installed += hook_net_shell32();

    HMODULE ntdll = GetModuleHandleA("ntdll.dll");
    if (ntdll != NULL) {
        fn_LdrRegisterDllNotification pReg = (fn_LdrRegisterDllNotification)GetProcAddress(ntdll, "LdrRegisterDllNotification");
        g_pfn_LdrUnregisterDllNotification = (fn_LdrUnregisterDllNotification)GetProcAddress(ntdll, "LdrUnregisterDllNotification");
        if (pReg != NULL && g_ldr_cookie == NULL) {
            pReg(0, on_ldr_dll_notification, NULL, &g_ldr_cookie);
        }
    }
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "net-isolate: installed %d client-level network hooks (loopback & LAN open, dns/proxy blocked)\n", installed);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// 把返回 DWORD 的 API 直接改写成 "mov eax, imm32; ret"，让游戏看到美国区域设置。
static void patch_ret_dword(const char *dll, const char *name, DWORD value)
{
    HMODULE m = GetModuleHandleA(dll);
    if (m == NULL) {
        return;
    }
    BYTE *p = (BYTE *)GetProcAddress(m, name);
    if (p == NULL) {
        return;
    }
    DWORD old = 0;
    if (!VirtualProtect(p, 6, PAGE_EXECUTE_READWRITE, &old)) {
        return;
    }
    p[0] = 0xB8;
    *(DWORD *)(p + 1) = value;
    p[5] = 0xC3;
    VirtualProtect(p, 6, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, 6);
}

// ---- 游戏窗口保护：直接 hook 游戏主窗口过程（RVA 0x38B7350）----
// 背景：客户端初始化 NGS 失败后会向刚创建的 "Dungeon Fighter Online" 主窗口
// 发 WM_CLOSE，窗口销毁导致后续 D3D9 CreateDevice / DirectInput 拿不到有效
// hwnd，游戏报 "Failed to set up the graphics system" 后退出。
// 在窗口过程入口拦截 WM_CLOSE/WM_DESTROY/WM_NCDESTROY，直接返回 0。
#define GAME_WNDPROC_RVA 0x38B7350

static void install_swap_detour(BYTE *addr, void *hookfn, BYTE *orig, BYTE *patch);

static WNDPROC g_wp_original = NULL;
static ULONGLONG g_wp_deadline = 0;

// ---- 中文输入法（IME）修复 ----
// 实测反汇编（DFO_unpacked.exe v2.24.0.124）发现美服客户端在 5 处阻断了中文 IME：
//   1. WM_SETFOCUS (0x38B775D) 与 WM_KEYDOWN (0x4FCB15C) 直接调用 DefWindowProcW(hwnd, WM_IME_SETCONTEXT, 0, ISC_SHOWUIALL) 反复关闭 IME 上下文；
//   2. WM_IME_SETCONTEXT (0x4FCB2BF) 把 lParam 清 0，隐藏输入法候选框；
//   3. WM_IME_STARTCOMPOSITION (0x4FCB08C) 把组合窗移到 (-1000, -1000)；
//   4. WM_IME_COMPOSITION (0x4FCA778) 读出 GCS_RESULTSTR 到栈缓冲后直接丢弃且吞掉消息，不写入 0x14A8216F0 字符缓冲也不走 DefWindowProcW；
//   5. CEditBox/CMultiEditBox 每帧检测到组合缓冲非空就调 ImmNotifyIME(CPS_CANCEL) 强行取消拼音组合。
// 修复：NOP 掉两处虚假的 WM_IME_SETCONTEXT(0) 调用；在主窗口过程拦截 IME 消息走原生
// DefWindowProcW 展示候选框，并在 GCS_RESULTSTR 提交时用 ImmGetCompositionStringW 读取
// UTF-16 字符串，逐字以 WM_CHAR 喂给游戏原窗口过程（0x4FCA500 原生接收任意 UTF-16 汉字）。
#ifndef IACE_DEFAULT
#define IACE_DEFAULT 0x0010
#endif
#ifndef NI_COMPOSITIONSTR
#define NI_COMPOSITIONSTR 0x0015
#endif
#ifndef CPS_CANCEL
#define CPS_CANCEL 0x0004
#endif
#ifndef MAPVK_VSC_TO_VK_EX
#define MAPVK_VSC_TO_VK_EX 3
#endif

typedef HIMC (WINAPI *pfn_ImmGetContext)(HWND);
typedef BOOL (WINAPI *pfn_ImmReleaseContext)(HWND, HIMC);
typedef LONG (WINAPI *pfn_ImmGetCompositionStringW)(HIMC, DWORD, LPVOID, DWORD);
typedef BOOL (WINAPI *pfn_ImmSetCompositionWindow)(HIMC, LPCOMPOSITIONFORM);
typedef BOOL (WINAPI *pfn_ImmSetCandidateWindow)(HIMC, LPCANDIDATEFORM);
typedef BOOL (WINAPI *pfn_ImmAssociateContextEx)(HWND, HIMC, DWORD);
typedef HIMC (WINAPI *pfn_ImmAssociateContext)(HWND, HIMC);
typedef BOOL (WINAPI *pfn_ImmNotifyIME)(HIMC, DWORD, DWORD, DWORD);
typedef UINT (WINAPI *pfn_ImmGetVirtualKey)(HWND);

static volatile LONG g_ime_fix_on = 1;
static volatile LONG g_ime_api_ready = 0;
static pfn_ImmGetContext g_pImmGetContext = NULL;
static pfn_ImmReleaseContext g_pImmReleaseContext = NULL;
static pfn_ImmGetCompositionStringW g_pImmGetCompositionStringW = NULL;
static pfn_ImmSetCompositionWindow g_pImmSetCompositionWindow = NULL;
static pfn_ImmSetCandidateWindow g_pImmSetCandidateWindow = NULL;
static pfn_ImmAssociateContextEx g_pImmAssociateContextEx = NULL;
static pfn_ImmAssociateContext g_pImmAssociateContext = NULL;
static pfn_ImmNotifyIME g_pImmNotifyIME = NULL;
static pfn_ImmGetVirtualKey g_pImmGetVirtualKey = NULL;
static int g_ime_anchor_x = 0;
static int g_ime_anchor_y = 0;
static int g_ime_anchor_valid = 0;
static int g_ime_composing = 0;
static LONG g_ime_log_budget = 8;

static int ime_ensure_api(void)
{
    if (InterlockedCompareExchange(&g_ime_api_ready, 0, 0) != 0) {
        return g_pImmGetContext != NULL && g_pImmReleaseContext != NULL && g_pImmGetCompositionStringW != NULL;
    }
    HMODULE imm = GetModuleHandleA("imm32.dll");
    if (imm == NULL) {
        imm = LoadLibraryA("imm32.dll");
    }
    if (imm != NULL) {
        g_pImmGetContext = (pfn_ImmGetContext)GetProcAddress(imm, "ImmGetContext");
        g_pImmReleaseContext = (pfn_ImmReleaseContext)GetProcAddress(imm, "ImmReleaseContext");
        g_pImmGetCompositionStringW = (pfn_ImmGetCompositionStringW)GetProcAddress(imm, "ImmGetCompositionStringW");
        g_pImmSetCompositionWindow = (pfn_ImmSetCompositionWindow)GetProcAddress(imm, "ImmSetCompositionWindow");
        g_pImmSetCandidateWindow = (pfn_ImmSetCandidateWindow)GetProcAddress(imm, "ImmSetCandidateWindow");
        g_pImmAssociateContextEx = (pfn_ImmAssociateContextEx)GetProcAddress(imm, "ImmAssociateContextEx");
        g_pImmAssociateContext = (pfn_ImmAssociateContext)GetProcAddress(imm, "ImmAssociateContext");
        g_pImmNotifyIME = (pfn_ImmNotifyIME)GetProcAddress(imm, "ImmNotifyIME");
        g_pImmGetVirtualKey = (pfn_ImmGetVirtualKey)GetProcAddress(imm, "ImmGetVirtualKey");
    }
    InterlockedExchange(&g_ime_api_ready, 1);
    return g_pImmGetContext != NULL && g_pImmReleaseContext != NULL && g_pImmGetCompositionStringW != NULL;
}

static void ime_position_windows(HWND hwnd)
{
    if (!ime_ensure_api()) {
        return;
    }
    HIMC himc = g_pImmGetContext(hwnd);
    if (himc == NULL) {
        return;
    }
    RECT rc;
    int x = 40;
    int y = 40;
    if (GetClientRect(hwnd, &rc)) {
        if (g_ime_anchor_valid) {
            x = g_ime_anchor_x;
            y = g_ime_anchor_y + 20;
        } else {
            x = 40;
            y = (rc.bottom > 120) ? (rc.bottom - 90) : 40;
        }
        int max_x = (rc.right > 280) ? (rc.right - 260) : 16;
        int max_y = (rc.bottom > 100) ? (rc.bottom - 80) : 16;
        if (x < 16) x = 16;
        if (x > max_x) x = max_x;
        if (y < 16) y = 16;
        if (y > max_y) y = max_y;
    }
    if (g_pImmSetCompositionWindow != NULL) {
        COMPOSITIONFORM cf;
        memset(&cf, 0, sizeof(cf));
        cf.dwStyle = CFS_POINT;
        cf.ptCurrentPos.x = x;
        cf.ptCurrentPos.y = y;
        g_pImmSetCompositionWindow(himc, &cf);
    }
    if (g_pImmSetCandidateWindow != NULL) {
        CANDIDATEFORM cand;
        memset(&cand, 0, sizeof(cand));
        cand.dwIndex = 0;
        cand.dwStyle = CFS_CANDIDATEPOS;
        cand.ptCurrentPos.x = x;
        cand.ptCurrentPos.y = y + 4;
        g_pImmSetCandidateWindow(himc, &cand);
    }
    g_pImmReleaseContext(hwnd, himc);
}

static void ime_commit_result_string(HWND hwnd)
{
    if (g_wp_original == NULL || !ime_ensure_api()) {
        return;
    }
    HIMC himc = g_pImmGetContext(hwnd);
    if (himc == NULL) {
        return;
    }
    LONG bytes = g_pImmGetCompositionStringW(himc, GCS_RESULTSTR, NULL, 0);
    if (bytes > 0) {
        wchar_t wbuf[1024];
        DWORD cap = (DWORD)((sizeof(wbuf) / sizeof(wbuf[0]) - 1) * sizeof(wchar_t));
        DWORD to_read = ((DWORD)bytes > cap) ? cap : (DWORD)bytes;
        LONG got = g_pImmGetCompositionStringW(himc, GCS_RESULTSTR, wbuf, to_read);
        if (got > 0) {
            int count = (int)(got / (LONG)sizeof(wchar_t));
            wbuf[count] = 0;
            for (int i = 0; i < count; i++) {
                wchar_t ch = wbuf[i];
                if (ch >= 0x20) {
                    g_wp_original(hwnd, WM_CHAR, (WPARAM)ch, 1);
                }
            }
            if (InterlockedDecrement(&g_ime_log_budget) >= 0 && g_log != NULL) {
                char utf8[512];
                utf8[0] = 0;
                WideCharToMultiByte(CP_UTF8, 0, wbuf, count, utf8, sizeof(utf8) - 1, NULL, NULL);
                utf8[sizeof(utf8) - 1] = 0;
                EnterCriticalSection(&g_cs);
                fprintf(g_log, "ime-fix: committed %d wchar(s) utf8=\"%s\"\n", count, utf8);
                fflush(g_log);
                LeaveCriticalSection(&g_cs);
            }
        }
    }
    g_pImmReleaseContext(hwnd, himc);
}

// ---- 输入框焦点追踪与 IME 上下文动态绑定 ----
// 全客户端仅有 3 类输入框（CEditBox / CMultiEditBox / 聊天输入框）会在获得焦点、可见且启用时
// 每帧调用 CIME::GetCharBuf (RVA 0x4FC9B30)。主循环每帧在 0x143A706A0 调用一次
// CEditBox::SetAnyEditFocused(0) (RVA 0x4F7AF20)。
#define IME_GET_CHAR_BUF_RVA  0x4FC9B30
#define IME_SET_EB8A_RVA      0x4F7AF20
#define IME_CHAR_BUF_RVA      0xA8216F0
#define IME_FOCUS_CTRL_ID_RVA 0x947A5D4
#define IME_EB8A_RVA          0xA80EB8A

static HWND g_ime_game_hwnd = NULL;
static DWORD g_ime_ui_tid = 0;
static volatile LONG g_ime_focus_hooks_ready = 0;
static volatile LONG g_ime_edit_active = 0;
static volatile LONG g_ime_edit_seen_this_frame = 0;
static int g_ime_edit_miss_frames = 0;
static volatile int g_ime_edit_focus_id = -1;
static volatile ULONGLONG g_ime_edit_last_tick_ms = 0;
static int g_ime_associated = -1;
static int g_ime_in_sync = 0;
static HIMC g_ime_saved_himc = NULL;
static BYTE *g_ime_char_buf_ptr = NULL;
static volatile int *g_ime_focus_id_ptr = NULL;
static volatile unsigned char *g_ime_eb8a_ptr = NULL;
static LONG g_ime_state_log_budget = 24;

static void ime_apply_state(HWND hwnd, int enable, int force)
{
    int want = enable ? 1 : 0;
    if (hwnd == NULL || !IsWindow(hwnd)) {
        return;
    }
    if (g_ime_ui_tid != 0 && GetCurrentThreadId() != g_ime_ui_tid) {
        return;
    }
    if (g_ime_in_sync) {
        return;
    }
    if (!force && g_ime_associated == want) {
        return;
    }
    if (!ime_ensure_api()) {
        return;
    }
    g_ime_in_sync = 1;
    if (!want) {
        HIMC himc = g_pImmGetContext(hwnd);
        if (himc != NULL) {
            if (g_pImmNotifyIME != NULL) {
                g_pImmNotifyIME(himc, NI_COMPOSITIONSTR, CPS_CANCEL, 0);
            }
            g_pImmReleaseContext(hwnd, himc);
        }
        g_ime_composing = 0;
        if (g_pImmAssociateContextEx != NULL) {
            g_pImmAssociateContextEx(hwnd, NULL, 0);
        } else if (g_pImmAssociateContext != NULL) {
            HIMC prev = g_pImmAssociateContext(hwnd, NULL);
            if (prev != NULL) {
                g_ime_saved_himc = prev;
            }
        }
        g_ime_associated = 0;
    } else {
        if (g_pImmAssociateContextEx != NULL) {
            g_pImmAssociateContextEx(hwnd, NULL, IACE_DEFAULT);
        } else if (g_pImmAssociateContext != NULL && g_ime_saved_himc != NULL) {
            g_pImmAssociateContext(hwnd, g_ime_saved_himc);
        }
        g_ime_associated = 1;
    }
    g_ime_in_sync = 0;
    if (g_log != NULL && InterlockedDecrement(&g_ime_state_log_budget) >= 0) {
        fprintf(g_log, "ime-fix: state -> %s (force=%d, hwnd=%p, focus=%d)\n",
                want ? "ENABLED" : "DISABLED", force, (void *)hwnd,
                g_ime_focus_id_ptr != NULL ? *g_ime_focus_id_ptr : -1);
        fflush(g_log);
    }
}

static void ime_on_editbox_poll(void)
{
    if (!g_ime_fix_on || !g_ime_focus_hooks_ready) {
        return;
    }
    InterlockedExchange(&g_ime_edit_seen_this_frame, 1);
    g_ime_edit_miss_frames = 0;
    g_ime_edit_last_tick_ms = GetTickCount64();
    if (g_ime_focus_id_ptr != NULL) {
        g_ime_edit_focus_id = *g_ime_focus_id_ptr;
    }
    if (InterlockedExchange(&g_ime_edit_active, 1) == 0) {
        ime_apply_state(g_ime_game_hwnd, 1, 0);
    }
}

static void ime_on_frame_tick(void)
{
    if (!g_ime_fix_on || !g_ime_focus_hooks_ready) {
        return;
    }
    if (InterlockedExchange(&g_ime_edit_seen_this_frame, 0) != 0) {
        g_ime_edit_miss_frames = 0;
        if (g_ime_associated != 1) {
            ime_apply_state(g_ime_game_hwnd, 1, 0);
        }
        return;
    }
    g_ime_edit_miss_frames++;
    int focus_changed = (g_ime_focus_id_ptr != NULL && *g_ime_focus_id_ptr != g_ime_edit_focus_id);
    if (InterlockedCompareExchange(&g_ime_edit_active, 0, 0) != 0) {
        if (focus_changed || g_ime_edit_miss_frames >= 2) {
            InterlockedExchange(&g_ime_edit_active, 0);
            ime_apply_state(g_ime_game_hwnd, 0, 0);
        }
    } else if (g_ime_associated != 0) {
        ime_apply_state(g_ime_game_hwnd, 0, 0);
    }
}

static void ime_refresh_focus_in_wndproc(HWND hwnd)
{
    if (!g_ime_focus_hooks_ready) {
        return;
    }
    if (InterlockedCompareExchange(&g_ime_edit_active, 0, 0) != 0) {
        int focus_changed = (g_ime_focus_id_ptr != NULL && *g_ime_focus_id_ptr != g_ime_edit_focus_id);
        ULONGLONG age = GetTickCount64() - g_ime_edit_last_tick_ms;
        if (focus_changed || age > 250) {
            InterlockedExchange(&g_ime_edit_active, 0);
            ime_apply_state(hwnd, 0, 0);
        } else if (g_ime_associated != 1) {
            ime_apply_state(hwnd, 1, 0);
        }
    } else if (g_ime_associated != 0) {
        ime_apply_state(hwnd, 0, 0);
    }
}

static void *__fastcall hook_cime_get_char_buf(void)
{
    ime_on_editbox_poll();
    return (void *)g_ime_char_buf_ptr;
}

static void __fastcall hook_editbox_set_eb8a(unsigned char val)
{
    if (g_ime_eb8a_ptr != NULL) {
        *g_ime_eb8a_ptr = val;
    }
    if (g_ime_fix_on && val == 0) {
        ime_on_frame_tick();
    }
}

static volatile ULONGLONG g_wep_last_lbtn_ms = 0;
static volatile ULONGLONG g_wep_last_rbtn_ms = 0;
static volatile int g_wep_last_click_x = 0;
static volatile int g_wep_last_click_y = 0;
static volatile UINT g_wep_last_click_msg = 0;

static LRESULT WINAPI hook_game_wndproc(HWND hwnd, UINT msg, WPARAM w, LPARAM l)
{
    if (msg == WM_CLOSE && GetTickCount64() < g_wp_deadline) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "window-guard: swallowed msg=0x%X for game window %p\n", msg, (void *)hwnd);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return 0;
    }
    switch (msg) {
    case WM_LBUTTONDOWN:
    case WM_LBUTTONUP:
    case WM_LBUTTONDBLCLK:
        g_wep_last_lbtn_ms = GetTickCount64();
        g_wep_last_click_x = (int)(short)LOWORD(l);
        g_wep_last_click_y = (int)(short)HIWORD(l);
        g_wep_last_click_msg = msg;
        break;
    case WM_RBUTTONDOWN:
    case WM_RBUTTONUP:
    case WM_RBUTTONDBLCLK:
        g_wep_last_rbtn_ms = GetTickCount64();
        g_wep_last_click_x = (int)(short)LOWORD(l);
        g_wep_last_click_y = (int)(short)HIWORD(l);
        g_wep_last_click_msg = msg;
        break;
    default:
        break;
    }
    if (g_ime_fix_on) {
        g_ime_game_hwnd = hwnd;
        g_ime_ui_tid = GetCurrentThreadId();
        ime_refresh_focus_in_wndproc(hwnd);
        int ime_allow = (!g_ime_focus_hooks_ready || InterlockedCompareExchange(&g_ime_edit_active, 0, 0) != 0);
        switch (msg) {
        case WM_LBUTTONDOWN:
            g_ime_anchor_x = (int)(short)LOWORD(l);
            g_ime_anchor_y = (int)(short)HIWORD(l);
            g_ime_anchor_valid = 1;
            break;
        case WM_KILLFOCUS:
            g_ime_composing = 0;
            break;
        case WM_IME_SETCONTEXT:
            if (ime_allow) {
                if (w != 0) {
                    l |= (LPARAM)ISC_SHOWUIALL;
                }
                return DefWindowProcW(hwnd, msg, w, l);
            }
            if (!g_ime_in_sync) {
                ime_apply_state(hwnd, 0, 1);
            }
            return DefWindowProcW(hwnd, msg, w, 0);
        case WM_IME_NOTIFY:
        case WM_IME_REQUEST:
            if (ime_allow) {
                return DefWindowProcW(hwnd, msg, w, l);
            }
            return 0;
        case WM_IME_STARTCOMPOSITION:
            if (ime_allow) {
                g_ime_composing = 1;
                ime_position_windows(hwnd);
                return DefWindowProcW(hwnd, msg, w, l);
            }
            g_ime_composing = 0;
            if (!g_ime_in_sync) {
                ime_apply_state(hwnd, 0, 1);
            }
            return 0;
        case WM_IME_COMPOSITION:
            if (ime_allow) {
                ime_position_windows(hwnd);
                if ((l & (LPARAM)GCS_RESULTSTR) != 0) {
                    ime_commit_result_string(hwnd);
                    return DefWindowProcW(hwnd, msg, w, l & ~(LPARAM)GCS_RESULTSTR);
                }
                return DefWindowProcW(hwnd, msg, w, l);
            }
            g_ime_composing = 0;
            if (!g_ime_in_sync) {
                ime_apply_state(hwnd, 0, 1);
            }
            return 0;
        case WM_IME_ENDCOMPOSITION:
            g_ime_composing = 0;
            if (ime_allow) {
                return DefWindowProcW(hwnd, msg, w, l);
            }
            return 0;
        case WM_IME_CHAR:
            if (ime_allow && w >= 0x20 && g_wp_original != NULL) {
                g_wp_original(hwnd, WM_CHAR, w, 1);
            }
            return 0;
        case WM_KEYDOWN:
        case WM_KEYUP:
            if (w == VK_PROCESSKEY) {
                if (ime_allow) {
                    return DefWindowProcW(hwnd, msg, w, l);
                }
                UINT real_vk = 0;
                if (ime_ensure_api() && g_pImmGetVirtualKey != NULL) {
                    real_vk = g_pImmGetVirtualKey(hwnd);
                }
                if (real_vk == 0 || real_vk == VK_PROCESSKEY) {
                    real_vk = MapVirtualKeyW((UINT)((l >> 16) & 0xFF), MAPVK_VSC_TO_VK_EX);
                }
                if (!g_ime_in_sync) {
                    ime_apply_state(hwnd, 0, 1);
                }
                if (real_vk != 0 && real_vk != VK_PROCESSKEY) {
                    w = (WPARAM)real_vk;
                    break;
                }
                return DefWindowProcW(hwnd, msg, w, l);
            }
            break;
        default:
            break;
        }
    }
    LRESULT plugin_res = 0;
    if (plugin_host_dispatch_wndproc(hwnd, msg, w, l, &plugin_res)) {
        return plugin_res;
    }
    LRESULT res = g_wp_original != NULL ? g_wp_original(hwnd, msg, w, l) : 0;
    if (g_ime_fix_on && g_ime_focus_hooks_ready &&
        InterlockedCompareExchange(&g_ime_edit_active, 0, 0) == 0 && !g_ime_in_sync) {
        if (msg == WM_INPUTLANGCHANGE || msg == WM_SETFOCUS ||
            (msg == WM_ACTIVATE && LOWORD(w) != WA_INACTIVE)) {
            ime_apply_state(hwnd, 0, 1);
        }
    }
    if (msg == WM_NCDESTROY) {
        // Gracefully shut down client plugins outside the OS loader lock before DllMain detach.
        plugin_host_shutdown();
    }
    return res;
}

static int is_rva_in_exe_image(HMODULE exe, DWORD rva, size_t len)
{
    if (exe == NULL || len == 0) {
        return 0;
    }
    const IMAGE_DOS_HEADER *dos = (const IMAGE_DOS_HEADER *)exe;
    if (dos->e_magic != IMAGE_DOS_SIGNATURE) {
        return 0;
    }
    const IMAGE_NT_HEADERS *nt = (const IMAGE_NT_HEADERS *)((const BYTE *)exe + dos->e_lfanew);
    if (nt->Signature != IMAGE_NT_SIGNATURE) {
        return 0;
    }
    DWORD image_size = nt->OptionalHeader.SizeOfImage;
    if (rva >= image_size || len > (size_t)(image_size - rva)) {
        return 0;
    }
    return 1;
}

static int patch_ime_jmp_stub16(HMODULE exe, DWORD rva, const BYTE expected[16], void *hook_fn)
{
    if (!is_rva_in_exe_image(exe, rva, 16)) {
        return 0;
    }
    BYTE *p = (BYTE *)exe + rva;
    if (memcmp(p, expected, 16) != 0) {
        if (g_log != NULL) {
            fprintf(g_log, "ime-fix: hook mismatch at %#x\n", rva);
            fflush(g_log);
        }
        return 0;
    }
    DWORD old = 0;
    if (!VirtualProtect(p, 16, PAGE_EXECUTE_READWRITE, &old)) {
        return 0;
    }
    p[0] = 0x48; p[1] = 0xB8;
    *(void **)(p + 2) = hook_fn;
    p[10] = 0xFF; p[11] = 0xE0;
    p[12] = 0x90; p[13] = 0x90; p[14] = 0x90; p[15] = 0x90;
    VirtualProtect(p, 16, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, 16);
    return 1;
}

static void patch_ime_focus_hooks(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    if (!is_rva_in_exe_image(exe, IME_GET_CHAR_BUF_RVA, 16) ||
        !is_rva_in_exe_image(exe, IME_SET_EB8A_RVA, 16) ||
        !is_rva_in_exe_image(exe, IME_CHAR_BUF_RVA, 8) ||
        !is_rva_in_exe_image(exe, IME_FOCUS_CTRL_ID_RVA, 4) ||
        !is_rva_in_exe_image(exe, IME_EB8A_RVA, 1)) {
        return;
    }
    g_ime_char_buf_ptr = (BYTE *)exe + IME_CHAR_BUF_RVA;
    g_ime_focus_id_ptr = (volatile int *)((BYTE *)exe + IME_FOCUS_CTRL_ID_RVA);
    g_ime_eb8a_ptr = (volatile unsigned char *)((BYTE *)exe + IME_EB8A_RVA);

    static const BYTE expected_get_buf[16] = {
        0x48, 0x8D, 0x05, 0xB9, 0x7B, 0x85, 0x05, 0xC3,
        0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC
    };
    static const BYTE expected_set_eb8a[16] = {
        0x88, 0x0D, 0x64, 0x3C, 0x89, 0x05, 0xC3, 0xCC,
        0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC, 0xCC
    };
    int ok1 = patch_ime_jmp_stub16(exe, IME_GET_CHAR_BUF_RVA, expected_get_buf, (void *)hook_cime_get_char_buf);
    int ok2 = patch_ime_jmp_stub16(exe, IME_SET_EB8A_RVA, expected_set_eb8a, (void *)hook_editbox_set_eb8a);
    if (ok1 && ok2) {
        InterlockedExchange(&g_ime_focus_hooks_ready, 1);
        if (g_log != NULL) {
            fprintf(g_log, "ime-fix: focus hooks installed\n");
            fflush(g_log);
        }
    }
}

static void install_window_guard(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const BYTE expected[] = {0x40,0x53,0x55,0x56,0x57,0x41,0x56,0x41,0x57,0x48,0x83,0xEC,0x68};
    if (!is_rva_in_exe_image(exe, GAME_WNDPROC_RVA, sizeof(expected))) {
        return;
    }
    BYTE *p = (BYTE *)exe + GAME_WNDPROC_RVA;
    // Exact 13-byte prologue consists only of pushes and sub rsp, 0x68.
    // Copy complete instructions into a trampoline, then use a RIP-indirect
    // jump back. No restore/call/repatch races and no lost reentrant messages.
    if (memcmp(p, expected, sizeof(expected)) != 0) {
        if (g_log) fprintf(g_log, "window-guard: prologue mismatch, not installed\n");
        return;
    }
    BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 4096, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (trampoline == NULL) return;
    memcpy(trampoline, expected, sizeof(expected));
    BYTE *jump = trampoline + sizeof(expected);
    jump[0] = 0xFF; jump[1] = 0x25;
    memset(jump + 2, 0, 4);
    *(void **)(jump + 6) = p + sizeof(expected);
    DWORD old = 0;
    if (!VirtualProtect(trampoline, 4096, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(p, sizeof(expected), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(trampoline, 0, MEM_RELEASE);
        return;
    }
    g_wp_original = (WNDPROC)(void *)trampoline;
    g_wp_deadline = GetTickCount64() + 30000;
    p[0] = 0x48; p[1] = 0xB8;
    *(void **)(p + 2) = (void *)hook_game_wndproc;
    p[10] = 0xFF; p[11] = 0xE0; p[12] = 0x90;
    VirtualProtect(p, sizeof(expected), old, &old);
    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
    FlushInstructionCache(GetCurrentProcess(), p, sizeof(expected));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "window-guard: hooked game wndproc at %p\n", (void *)p);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void install_locale_hooks(void)
{
    static const char *dlls[] = { "kernel32.dll", "kernelbase.dll" };
    for (int i = 0; i < 2; i++) {
        const char *dll = dlls[i];
        patch_ret_dword(dll, "GetACP", 1252);                  // 英语 ANSI 代码页
        patch_ret_dword(dll, "GetOEMCP", 437);
        patch_ret_dword(dll, "GetSystemDefaultLCID", 0x0409);  // en-US
        patch_ret_dword(dll, "GetUserDefaultLCID", 0x0409);
        patch_ret_dword(dll, "GetSystemDefaultLangID", 0x0409);
        patch_ret_dword(dll, "GetUserDefaultLangID", 0x0409);
        patch_ret_dword(dll, "GetSystemDefaultUILanguage", 0x0409);
        patch_ret_dword(dll, "GetUserDefaultUILanguage", 0x0409);
        patch_ret_dword(dll, "GetThreadLocale", 0x0409);
        patch_ret_dword(dll, "GetConsoleCP", 437);
        patch_ret_dword(dll, "GetConsoleOutputCP", 437);
    }
}

// 按 RVA 给主程序打内存补丁（校验原字节后写入）。US100 专用补丁点后续按需加入。
static void patch_game_bytes(DWORD rva, const BYTE *expected, const BYTE *replacement, int len)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL || len <= 0 || !is_rva_in_exe_image(exe, rva, (size_t)len)) {
        return;
    }
    BYTE *p = (BYTE *)exe + rva;
    if (memcmp(p, expected, len) != 0) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "patch %#x: unexpected bytes", rva);
            for (int i = 0; i < len; i++) {
                fprintf(g_log, " %02X", p[i]);
            }
            fprintf(g_log, "\n");
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return;
    }
    DWORD old = 0;
    VirtualProtect(p, len, PAGE_EXECUTE_READWRITE, &old);
    memcpy(p, replacement, len);
    VirtualProtect(p, len, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, len);
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "patch %#x: patched\n", rva);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void *(__fastcall *g_orig_find_npc)(void *mgr, unsigned int npc_id) = NULL;
static void *(__fastcall *g_fn_open_window)(void *ui_mgr, int win_id, void *a3, void *a4) = NULL;
static void **g_ui_mgr_ptr = NULL;

static void *__fastcall hook_move_to_npc_find(void *mgr, unsigned int npc_id)
{
    // Event 500 (灵魂之铁砧 / Anvil of Souls) calendar.xui 的「前往灵魂铁砧」按钮指向
    // NPC 100000592，但该 2021 活动 NPC 未放置在主城中导致 FindNpc 返回 NULL 毫无反应。
    // 直接打开灵魂铁砧主窗口 0x2a6 (UI/Event/20200709_ForgeOfSouls/upgrade_and_spec.xui)。
    if (npc_id == 100000592u && g_fn_open_window != NULL && g_ui_mgr_ptr != NULL && *g_ui_mgr_ptr != NULL) {
        g_fn_open_window(*g_ui_mgr_ptr, 0x2a6, NULL, NULL);
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "ev500-fix: redirected move_to_npc(100000592) -> OpenWindow(0x2a6)\n");
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return NULL;
    }
    return g_orig_find_npc != NULL ? g_orig_find_npc(mgr, npc_id) : NULL;
}

static void patch_ev500_soul_anvil_ui(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    // 1) US100 2023 PVF 的 Event/EventGift.evt 移除了 2021 年事件 10002 (gift 77/78)，
    //    导致 Window 0x2a5 (calendar.xui) 隐藏「领取」按钮并显示已完成勾号。
    //    三处检查均未解引用 FindEvent(10002) 返回值，NOP 掉 je 后按服务端 NOTI 2272 状态正常显示并可领取。
    static const BYTE refresh_je[] = { 0x74, 0x62 };
    static const BYTE nop2[]       = { 0x90, 0x90 };
    static const BYTE setup_je[]   = { 0x0F, 0x84, 0xDF, 0x02, 0x00, 0x00 };
    static const BYTE click_je[]   = { 0x0F, 0x84, 0xEC, 0x00, 0x00, 0x00 };
    static const BYTE nop6[]       = { 0x90, 0x90, 0x90, 0x90, 0x90, 0x90 };
    patch_game_bytes(0x144FDA1, refresh_je, nop2, 2);
    patch_game_bytes(0x144F41E, setup_je, nop6, 6);
    patch_game_bytes(0x144DEAB, click_je, nop6, 6);

    // 2) 重定向 move_to_npc (RVA 0x365DA2C, 13B) 中的 FindNpc 调用，点击「前往灵魂铁砧」时直开窗口 0x2a6。
    static const DWORD move_rva = 0x365DA2C;
    static const BYTE move_expected[] = {
        0x8B, 0xD6,                         // mov edx, esi
        0x48, 0x8B, 0xC8,                   // mov rcx, rax
        0xE8, 0x5A, 0xE5, 0x3B, 0x00,       // call 0x143a1bf90 (FindNpc)
        0x48, 0x8B, 0xF8                    // mov rdi, rax
    };
    if (!is_rva_in_exe_image(exe, move_rva, sizeof(move_expected)) ||
        !is_rva_in_exe_image(exe, 0x3A1BF90, 16) ||
        !is_rva_in_exe_image(exe, 0x47F6D80, 16) ||
        !is_rva_in_exe_image(exe, 0x9788E00, 8)) {
        return;
    }
    BYTE *site = (BYTE *)exe + move_rva;
    if (memcmp(site, move_expected, sizeof(move_expected)) != 0) {
        return;
    }
    BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (stub == NULL) {
        return;
    }
    g_orig_find_npc = (void *(__fastcall *)(void *, unsigned int))((BYTE *)exe + 0x3A1BF90);
    g_fn_open_window = (void *(__fastcall *)(void *, int, void *, void *))((BYTE *)exe + 0x47F6D80);
    g_ui_mgr_ptr = (void **)((BYTE *)exe + 0x9788E00);

    // stub:
    //   8B D6                 mov edx, esi
    //   48 8B C8              mov rcx, rax
    //   49 BB <hook_fn>       mov r11, hook_move_to_npc_find
    //   41 FF D3              call r11
    //   48 8B F8              mov rdi, rax
    //   FF 25 00 00 00 00 <ret_addr>
    int k = 0;
    stub[k++] = 0x8B; stub[k++] = 0xD6;
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0xC8;
    stub[k++] = 0x49; stub[k++] = 0xBB;
    *(void **)(stub + k) = (void *)hook_move_to_npc_find; k += 8;
    stub[k++] = 0x41; stub[k++] = 0xFF; stub[k++] = 0xD3;
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0xF8;
    stub[k++] = 0xFF; stub[k++] = 0x25;
    memset(stub + k, 0, 4); k += 4;
    *(void **)(stub + k) = site + sizeof(move_expected); k += 8;

    DWORD old = 0;
    if (!VirtualProtect(stub, 64, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(site, sizeof(move_expected), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(stub, 0, MEM_RELEASE);
        return;
    }
    // Patch site (13B): 49 BB <stub> 41 FF E3 90 (mov r11, stub; jmp r11; nop)
    // Wait: mov r11 is 10B + jmp r11 is 3B = 13B exact!
    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)stub;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    VirtualProtect(site, sizeof(move_expected), old, &old);
    FlushInstructionCache(GetCurrentProcess(), stub, 64);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(move_expected));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "ev500-fix: hooked move_to_npc(100000592) at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void (__fastcall *g_orig_expert_draw_in_rect)(void *renderer, const RECT *dst_rect, void **sprite_sp) = NULL;

static void __fastcall hook_expert_produce_gauge_draw(void *renderer, RECT *dst_rect, void **sprite_sp)
{
    if (g_orig_expert_draw_in_rect == NULL) {
        return;
    }
    if (renderer == NULL || dst_rect == NULL || sprite_sp == NULL || sprite_sp[0] == NULL ||
        *(const int *)((const BYTE *)renderer + 0x24) != 7) {
        g_orig_expert_draw_in_rect(renderer, dst_rect, sprite_sp);
        return;
    }

    void *sprite = sprite_sp[0];
    unsigned short sp_w = *(const unsigned short *)((const BYTE *)sprite + 0x3C);
    unsigned short sp_h = *(const unsigned short *)((const BYTE *)sprite + 0x3E);
    short off_x = *(const short *)((const BYTE *)sprite + 0x40);
    short off_y = *(const short *)((const BYTE *)sprite + 0x42);
    int track_h = dst_rect->bottom - dst_rect->top;
    int orig_w  = dst_rect->right  - dst_rect->left;

    if (sp_w == 0 || sp_h == 0 || (int)sp_h >= track_h || (off_x == 0 && off_y == 0)) {
        g_orig_expert_draw_in_rect(renderer, dst_rect, sprite_sp);
        return;
    }

    int track_w = (int)sp_w + 2 * (int)off_x;
    if (track_w < (int)sp_w) {
        track_w = (int)sp_w;
    }
    int fill_w = 0;
    if (orig_w > 0) {
        fill_w = (orig_w * (int)sp_w + track_w / 2) / track_w;
        if (fill_w < 1) {
            fill_w = 1;
        }
        if (fill_w > (int)sp_w) {
            fill_w = (int)sp_w;
        }
    }
    if (fill_w > 0) {
        RECT src_rc   = { 0, 0, fill_w, (int)sp_h };
        RECT fixed_rc = { dst_rect->left, dst_rect->top, dst_rect->left + fill_w, dst_rect->top + (int)sp_h };
        void **vt = *(void ***)sprite;
        ((void (__fastcall *)(void *, const RECT *, const RECT *, void *))vt[0x188 / 8])(sprite, &fixed_rc, &src_rc, renderer);
    }

    RECT empty_rc = { 0, 0, 0, 0 };
    g_orig_expert_draw_in_rect(renderer, &empty_rc, sprite_sp);
}

static void patch_expert_produce_gauge_align(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    // 副职业窗口 (CExpertProduceWindow::Draw, RVA 0x04AFD930) 将 frame 1 (173x3, off=(3,3))
    // 按 frame 2 轨道全尺寸 (179x9) 且 src_rect=NULL 拉伸绘制，导致 scale_y=3.0 纵向溢出到底框外。
    // Hook 调用点 RVA 0x04AFDDF2，按等比 1:1 src_rect/dst_rect 裁切绘制以保留原生 off=(3,3) 居中对齐。
    static const DWORD site_rva = 0x04AFDDF2;
    static const DWORD draw_rva = 0x04F3F570;
    static const DWORD renderer_ptr_rva = 0x0A4B8930;
    static const BYTE expected[16] = {
        0x48, 0x8D, 0x55, 0xD0,                         // lea rdx, [rbp - 0x30]
        0x48, 0x8B, 0x0D, 0x33, 0xAB, 0x9B, 0x05,       // mov rcx, qword ptr [rip + 0x59bab33]
        0xE8, 0x6E, 0x17, 0x44, 0x00                    // call 0x04F3F570
    };
    if (!is_rva_in_exe_image(exe, site_rva, sizeof(expected)) ||
        !is_rva_in_exe_image(exe, draw_rva, 16) ||
        !is_rva_in_exe_image(exe, renderer_ptr_rva, 8)) {
        return;
    }
    BYTE *site = (BYTE *)exe + site_rva;
    if (memcmp(site, expected, sizeof(expected)) != 0) {
        return;
    }
    BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (stub == NULL) {
        return;
    }
    g_orig_expert_draw_in_rect = (void (__fastcall *)(void *, const RECT *, void **))((BYTE *)exe + draw_rva);

    int k = 0;
    stub[k++] = 0x48; stub[k++] = 0x8D; stub[k++] = 0x55; stub[k++] = 0xD0; // lea rdx, [rbp - 0x30]
    stub[k++] = 0x48; stub[k++] = 0xB8;                                     // mov rax, &g_renderer_ptr
    *(void **)(stub + k) = (void *)((BYTE *)exe + renderer_ptr_rva); k += 8;
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0x08;                   // mov rcx, [rax]
    stub[k++] = 0x49; stub[k++] = 0xBB;                                     // mov r11, hook_fn
    *(void **)(stub + k) = (void *)hook_expert_produce_gauge_draw; k += 8;
    stub[k++] = 0x41; stub[k++] = 0xFF; stub[k++] = 0xD3;                   // call r11
    stub[k++] = 0xFF; stub[k++] = 0x25;                                     // jmp [rip+0]
    memset(stub + k, 0, 4); k += 4;
    *(void **)(stub + k) = site + sizeof(expected); k += 8;

    DWORD old_stub = 0;
    DWORD old_site = 0;
    if (!VirtualProtect(stub, 64, PAGE_EXECUTE_READ, &old_stub) ||
        !VirtualProtect(site, sizeof(expected), PAGE_EXECUTE_READWRITE, &old_site)) {
        VirtualFree(stub, 0, MEM_RELEASE);
        return;
    }
    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)stub;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    site[13] = 0x90; site[14] = 0x90; site[15] = 0x90;
    VirtualProtect(site, sizeof(expected), old_site, &old_site);
    FlushInstructionCache(GetCurrentProcess(), stub, 64);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(expected));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "expert-gauge-fix: hooked 0x04AFDDF2 at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void patch_ev802_blitz_pass_select(void)
{
    // Event 802 (合金通行证) 选角界面两处原生限制修复：
    // 1) 0x1410a5f43 (je skip if !ev851) 与 0x1410a5f59 (jne skip if ev802) 构成死代码，
    //    导致在选角界面点击「指定角色」按钮永远无法打开确认弹窗 0x68a (setpasscharconfirm.xui)。
    // 2) 0x1410a5a5e/7c 与 0x1410a5d2b/3a 仅放行男枪手·合金战士 (Job=2, GrowType=5)，
    //    NOP 后允许账号内任意角色通过「指定角色」绑定 Event 802（仍保留已绑定拦截）。
    static const BYTE nop2[] = { 0x90, 0x90 };
    static const BYTE nop6[] = { 0x90, 0x90, 0x90, 0x90, 0x90, 0x90 };

    static const BYTE click_je_ev851[] = { 0x74, 0x6B };
    static const BYTE click_jne_ev802[] = { 0x75, 0x55 };
    patch_game_bytes(0x10A5F43, click_je_ev851, nop2, 2);
    patch_game_bytes(0x10A5F59, click_jne_ev802, nop2, 2);

    static const BYTE norm_job_jne[]  = { 0x0F, 0x85, 0xD3, 0x00, 0x00, 0x00 };
    static const BYTE norm_grow_jne[] = { 0x0F, 0x85, 0xB5, 0x00, 0x00, 0x00 };
    static const BYTE page_job_jne[]  = { 0x0F, 0x85, 0xC4, 0x00, 0x00, 0x00 };
    static const BYTE page_grow_jne[] = { 0x0F, 0x85, 0xB5, 0x00, 0x00, 0x00 };
    patch_game_bytes(0x10A5A5E, norm_job_jne, nop6, 6);
    patch_game_bytes(0x10A5A7C, norm_grow_jne, nop6, 6);
    patch_game_bytes(0x10A5D2B, page_job_jne, nop6, 6);
    patch_game_bytes(0x10A5D3A, page_grow_jne, nop6, 6);
}

static int __fastcall should_emit_level_gap_chat_notice(void)
{
    static ULONGLONG g_last_level_gap_chat_ms = 0;
    ULONGLONG now = GetTickCount64();
    int emit = 1;

    EnterCriticalSection(&g_cs);
    if (g_last_level_gap_chat_ms != 0 && (now - g_last_level_gap_chat_ms) < 60000ULL) {
        emit = 0;
    } else {
        g_last_level_gap_chat_ms = now;
    }
    LeaveCriticalSection(&g_cs);
    return emit;
}

static void patch_level_gap_chat_dedup(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    // 0x4BF40E5..0x4BF40F2 (13B) in CSelectDungeonSlot::vtable+0x158 (0x4BF3E10):
    // 切换/打开地下城选择窗口时，若选定或悬停的地下城与角色等级差过大，客户端会反复向系统频道输出
    // DSTR 100007193，导致聊天框连续刷出多条重复警告。此处对聊天框分支做 60 秒去重，保留浮动提示条。
    static const DWORD site_rva = 0x4BF40E5;
    static const DWORD resume_rva = 0x4BF40F2;
    static const DWORD skip_rva = 0x4BF4130;
    static const DWORD dstr_rva = 0x523FFA0;
    static const BYTE expected_site[] = {
        0xB9, 0x19, 0xFD, 0xF5, 0x05,       // mov ecx, 0x5f5fd19 (100007193)
        0xE8, 0xB1, 0xBE, 0x64, 0x00,       // call 0x14523ffa0
        0x48, 0x8B, 0xD8                    // mov rbx, rax
    };
    static const BYTE expected_skip[] = {
        0x48, 0x8D, 0x8D, 0x00, 0x01, 0x00, 0x00  // lea rcx, [rbp + 0x100]
    };

    if (!is_rva_in_exe_image(exe, site_rva, sizeof(expected_site)) ||
        !is_rva_in_exe_image(exe, skip_rva, sizeof(expected_skip)) ||
        !is_rva_in_exe_image(exe, dstr_rva, 16)) {
        return;
    }

    BYTE *site = (BYTE *)exe + site_rva;
    BYTE *skip_target = (BYTE *)exe + skip_rva;
    if (memcmp(site, expected_site, sizeof(expected_site)) != 0 ||
        memcmp(skip_target, expected_skip, sizeof(expected_skip)) != 0) {
        return;
    }

    BYTE *stub = (BYTE *)VirtualAlloc(NULL, 128, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (stub == NULL) {
        return;
    }

    int k = 0;
    // call should_emit_level_gap_chat_notice()
    stub[k++] = 0x49; stub[k++] = 0xBB;
    *(void **)(stub + k) = (void *)should_emit_level_gap_chat_notice; k += 8;
    stub[k++] = 0x41; stub[k++] = 0xFF; stub[k++] = 0xD3;
    // test eax, eax; jz skip_chat
    stub[k++] = 0x85; stub[k++] = 0xC0;
    stub[k++] = 0x74;
    int jz_disp_pos = k++;

    // emit chat notice: mov ecx, 0x5f5fd19; call dstr; mov rbx, rax; jmp resume
    stub[k++] = 0xB9; stub[k++] = 0x19; stub[k++] = 0xFD; stub[k++] = 0xF5; stub[k++] = 0x05;
    stub[k++] = 0x49; stub[k++] = 0xBB;
    *(void **)(stub + k) = (void *)((BYTE *)exe + dstr_rva); k += 8;
    stub[k++] = 0x41; stub[k++] = 0xFF; stub[k++] = 0xD3;
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0xD8;
    stub[k++] = 0xFF; stub[k++] = 0x25;
    memset(stub + k, 0, 4); k += 4;
    *(void **)(stub + k) = (void *)((BYTE *)exe + resume_rva); k += 8;

    // skip_chat:
    stub[jz_disp_pos] = (BYTE)(k - (jz_disp_pos + 1));
    stub[k++] = 0xFF; stub[k++] = 0x25;
    memset(stub + k, 0, 4); k += 4;
    *(void **)(stub + k) = (void *)skip_target; k += 8;

    DWORD old = 0;
    if (!VirtualProtect(stub, 128, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(site, sizeof(expected_site), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(stub, 0, MEM_RELEASE);
        return;
    }
    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)stub;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    VirtualProtect(site, sizeof(expected_site), old, &old);
    FlushInstructionCache(GetCurrentProcess(), stub, 128);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(expected_site));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "level-gap-chat-dedup: hooked 0x4bf40e5 at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static BYTE *g_equip_sell_exe_base = NULL;
static unsigned int (__fastcall *g_orig_equip_get_sell_price)(void *item) = NULL;

static unsigned int read_anticheat_u32(const void *p)
{
    return (*(const unsigned int *)p ^ 0x1F2A025CU) - 4U;
}

static unsigned int fallback_equip_base_price(unsigned int repair_price, int min_level, int rarity)
{
    static const unsigned int rarity_mult[8] = { 400U, 600U, 800U, 1200U, 1500U, 900U, 1300U, 2000U };
    if (repair_price > 0U) {
        unsigned __int64 p = ((unsigned __int64)repair_price * 5ULL) / 4ULL;
        if (p > 0xFFFFFFFFULL) {
            return 0xFFFFFFFFU;
        }
        return (unsigned int)p;
    }
    int lv = min_level > 0 ? min_level : 1;
    if (lv > 200) {
        lv = 200;
    }
    int r = (rarity >= 0 && rarity < 8) ? rarity : 0;
    return (unsigned int)lv * rarity_mult[r];
}

static unsigned int __fastcall hook_equip_get_sell_price(void *item)
{
    if (item == NULL || g_equip_sell_exe_base == NULL) {
        return 0U;
    }
    unsigned int native_price = *(const unsigned int *)((const BYTE *)item + 0x14C);
    if (native_price != 0U && g_orig_equip_get_sell_price != NULL) {
        return g_orig_equip_get_sell_price(item);
    }
    void **vt = *(void ***)item;
    if (vt == NULL) {
        return 0U;
    }
    if (((BYTE (__fastcall *)(void *))vt[0xF0 / 8])(item) == 0) {
        return 0U;
    }
    void *extra = ((void *(__fastcall *)(void *))vt[0x358 / 8])(item);
    if (extra == NULL || ((BYTE (__fastcall *)(void *))(g_equip_sell_exe_base + 0x391E040))(extra) != 0) {
        return 0U;
    }
    unsigned int base_price = 0U;
    if (((BYTE (__fastcall *)(void *))(g_equip_sell_exe_base + 0x391DFB0))((BYTE *)item + 0x1550) != 0) {
        base_price = read_anticheat_u32((const BYTE *)item + 0x1258);
    }
    if (base_price == 0U) {
        unsigned int repair_price = read_anticheat_u32((const BYTE *)item + 0x120);
        int min_level = *(const int *)((const BYTE *)item + 0xA0);
        int rarity = *(const int *)((const BYTE *)item + 0x340);
        base_price = fallback_equip_base_price(repair_price, min_level, rarity);
    }
    void *equip_info = ((void *(__fastcall *)(void *))vt[0x338 / 8])(item);
    unsigned int max_dur = equip_info != NULL ? read_anticheat_u32((const BYTE *)equip_info + 0x0C) : 0U;
    unsigned int cur_dur = read_anticheat_u32((const BYTE *)extra + 0x30);
    BYTE rate_idx = *((const BYTE *)item + 0x888);
    return ((unsigned int (__fastcall *)(unsigned int, unsigned int, unsigned int, BYTE))(g_equip_sell_exe_base + 0x51D89B0))(
        base_price, cur_dur, max_dur, rate_idx);
}

static void patch_equip_sell_price_fallback(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const DWORD site_rva = 0x3ACB930;
    static const DWORD resume_rva = 0x3ACB93D;
    static const BYTE expected_site[] = {
        0x40, 0x53,                         // push rbx
        0x48, 0x83, 0xEC, 0x30,             // sub rsp, 0x30
        0x83, 0xB9, 0x4C, 0x01, 0x00, 0x00, 0x00 // cmp dword ptr [rcx + 0x14c], 0
    };
    if (!is_rva_in_exe_image(exe, site_rva, sizeof(expected_site)) ||
        !is_rva_in_exe_image(exe, 0x391E040, 16) ||
        !is_rva_in_exe_image(exe, 0x391DFB0, 16) ||
        !is_rva_in_exe_image(exe, 0x51D89B0, 16)) {
        return;
    }
    BYTE *site = (BYTE *)exe + site_rva;
    if (memcmp(site, expected_site, sizeof(expected_site)) != 0) {
        return;
    }
    BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 128, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (trampoline == NULL) {
        return;
    }
    int k = 0;
    memcpy(trampoline + k, expected_site, sizeof(expected_site));
    k += (int)sizeof(expected_site);
    trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
    memset(trampoline + k, 0, 4); k += 4;
    *(void **)(trampoline + k) = (void *)((BYTE *)exe + resume_rva); k += 8;

    DWORD old = 0;
    if (!VirtualProtect(trampoline, 128, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(site, sizeof(expected_site), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(trampoline, 0, MEM_RELEASE);
        return;
    }
    g_equip_sell_exe_base = (BYTE *)exe;
    g_orig_equip_get_sell_price = (unsigned int (__fastcall *)(void *))trampoline;

    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)hook_equip_get_sell_price;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    VirtualProtect(site, sizeof(expected_site), old, &old);
    FlushInstructionCache(GetCurrentProcess(), trampoline, 128);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(expected_site));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "equip-sell-price-fallback: hooked 0x3acb930 at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static BYTE *g_wep_exe_base = NULL;
static DWORD g_wep_exe_size = 0;
static BYTE (__fastcall *g_orig_send_equip_item)(void *mgr, int src_slot, int dst_slot, int count, int reason, BYTE flag) = NULL;
static void *(__fastcall *g_wep_get_slot_item)(void *mgr, int slot) = NULL;
static BYTE (__fastcall *g_wep_is_window_open)(void *ui_mgr, int win_id) = NULL;
static void **g_wep_ui_mgr_ptr = NULL;
static void **g_wep_bag0_ptr = NULL;

static BYTE __fastcall hook_send_equip_item(void *mgr, int src_slot, int dst_slot, int count, int reason, BYTE flag)
{
    if (g_wep_exe_base != NULL && dst_slot == 12 && mgr != NULL &&
        g_wep_bag0_ptr != NULL && mgr == *g_wep_bag0_ptr && g_wep_get_slot_item != NULL) {
        void *src_item = g_wep_get_slot_item(mgr, src_slot);
        if (src_item == NULL) {
            const BYTE *caller_addr = (const BYTE *)_ReturnAddress();
            unsigned long long caller_rva = 0ULL;
            if (caller_addr >= g_wep_exe_base &&
                (size_t)(caller_addr - g_wep_exe_base) < (size_t)g_wep_exe_size) {
                caller_rva = (unsigned long long)(caller_addr - g_wep_exe_base);
            }
            int inv_open = 0;
            if (g_wep_is_window_open != NULL && g_wep_ui_mgr_ptr != NULL && *g_wep_ui_mgr_ptr != NULL) {
                inv_open = (int)g_wep_is_window_open(*g_wep_ui_mgr_ptr, 0x17F);
            }
            ULONGLONG now = GetTickCount64();
            ULONGLONG l_ts = g_wep_last_lbtn_ms;
            ULONGLONG r_ts = g_wep_last_rbtn_ms;
            ULONGLONG dt_l = (l_ts != 0 && now >= l_ts) ? (now - l_ts) : 0xFFFFFFFFULL;
            ULONGLONG dt_r = (r_ts != 0 && now >= r_ts) ? (now - r_ts) : 0xFFFFFFFFULL;
            int l_down = (GetAsyncKeyState(VK_LBUTTON) & 0x8000) != 0 ? 1 : 0;
            int r_down = (GetAsyncKeyState(VK_RBUTTON) & 0x8000) != 0 ? 1 : 0;

            int allow = 0;
            if (caller_rva == 0x39A5506ULL) {
                allow = (inv_open != 0 && (r_down || dt_r <= 500ULL)) ? 1 : 0;
            } else if (caller_rva == 0x39A43B2ULL || caller_rva == 0x39A47DBULL ||
                       caller_rva == 0x3B24A85ULL || caller_rva == 0x480E07DULL ||
                       caller_rva == 0x48F6C0DULL || caller_rva == 0x3B2223CULL) {
                allow = (l_down || dt_l <= 500ULL) ? 1 : 0;
            }

            if (g_log != NULL) {
                EnterCriticalSection(&g_cs);
                fprintf(g_log,
                        "weapon-unequip-guard: %s caller_rva=0x%llX src=%d dst=%d cnt=%d reason=%d flag=%u inv=%d l_down=%d r_down=%d dt_l=%llu dt_r=%llu last_msg=0x%X pos=(%d,%d)\n",
                        allow ? "ALLOW" : "BLOCK",
                        caller_rva, src_slot, dst_slot, count, reason, (unsigned int)flag,
                        inv_open, l_down, r_down,
                        (unsigned long long)dt_l, (unsigned long long)dt_r,
                        (unsigned int)g_wep_last_click_msg, g_wep_last_click_x, g_wep_last_click_y);
                fflush(g_log);
                LeaveCriticalSection(&g_cs);
            }
            log_stack(allow ? "weapon_unequip_allow" : "weapon_unequip_block");
            if (!allow) {
                return 0;
            }
        }
    }
    return g_orig_send_equip_item != NULL ? g_orig_send_equip_item(mgr, src_slot, dst_slot, count, reason, flag) : 0;
}

static void patch_weapon_auto_unequip_guard(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const DWORD site_rva = 0x3B22F10;
    static const DWORD resume_rva = 0x3B22F1D;
    static const BYTE expected_site[] = {
        0x40, 0x55, 0x53, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57
    };
    if (!is_rva_in_exe_image(exe, site_rva, sizeof(expected_site)) ||
        !is_rva_in_exe_image(exe, 0x3B1E100, 16) ||
        !is_rva_in_exe_image(exe, 0x47EF890, 16) ||
        !is_rva_in_exe_image(exe, 0x9788E00, 8) ||
        !is_rva_in_exe_image(exe, 0x9788E08, 8)) {
        return;
    }
    BYTE *site = (BYTE *)exe + site_rva;
    if (memcmp(site, expected_site, sizeof(expected_site)) != 0) {
        return;
    }
    BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 128, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (trampoline == NULL) {
        return;
    }
    int k = 0;
    memcpy(trampoline + k, expected_site, sizeof(expected_site));
    k += (int)sizeof(expected_site);
    trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
    memset(trampoline + k, 0, 4); k += 4;
    *(void **)(trampoline + k) = (void *)((BYTE *)exe + resume_rva); k += 8;

    DWORD old = 0;
    if (!VirtualProtect(trampoline, 128, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(site, sizeof(expected_site), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(trampoline, 0, MEM_RELEASE);
        return;
    }
    const IMAGE_DOS_HEADER *dos = (const IMAGE_DOS_HEADER *)exe;
    const IMAGE_NT_HEADERS *nt = (const IMAGE_NT_HEADERS *)((const BYTE *)exe + dos->e_lfanew);
    g_wep_exe_base = (BYTE *)exe;
    g_wep_exe_size = nt->OptionalHeader.SizeOfImage;
    g_orig_send_equip_item = (BYTE (__fastcall *)(void *, int, int, int, int, BYTE))trampoline;
    g_wep_get_slot_item = (void *(__fastcall *)(void *, int))((BYTE *)exe + 0x3B1E100);
    g_wep_is_window_open = (BYTE (__fastcall *)(void *, int))((BYTE *)exe + 0x47EF890);
    g_wep_ui_mgr_ptr = (void **)((BYTE *)exe + 0x9788E00);
    g_wep_bag0_ptr = (void **)((BYTE *)exe + 0x9788E08);

    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)hook_send_equip_item;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    VirtualProtect(site, sizeof(expected_site), old, &old);
    FlushInstructionCache(GetCurrentProcess(), trampoline, 128);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(expected_site));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "weapon-unequip-guard: hooked 0x3b22f10 at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void *(__fastcall *g_orig_refstr_assign)(void *dst, const void *src) = NULL;
static volatile LONG g_refstr_null_hits = 0;

static void *__fastcall hook_refstr_assign(void *dst, const void *src)
{
    if (dst == NULL || (ULONG_PTR)src < 0x10000ULL) {
        LONG hits = InterlockedIncrement(&g_refstr_null_hits);
        if (hits <= 8 && g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "partset-null-guard: blocked refstr_assign(dst=%p, src=%p) caller=%p hit=%ld\n",
                    dst, src, _ReturnAddress(), hits);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return dst;
    }
    return g_orig_refstr_assign(dst, src);
}

static void patch_partset_null_guard(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }

    // Site 1: CItem::LoadPartSet (0x3AB7B41, 18B) — guard NULL [rcx + 0x38] on matched map node.
    static const DWORD site1_rva = 0x3AB7B41;
    static const BYTE site1_expected[] = {
        0x3B, 0x51, 0x20,
        0x0F, 0x8C, 0x1A, 0x04, 0x00, 0x00,
        0x49, 0x3B, 0xC8,
        0x0F, 0x84, 0x11, 0x04, 0x00, 0x00
    };
    if (is_rva_in_exe_image(exe, site1_rva, sizeof(site1_expected)) &&
        is_rva_in_exe_image(exe, 0x3AB7B53, 1) &&
        is_rva_in_exe_image(exe, 0x3AB7F64, 1)) {
        BYTE *site = (BYTE *)exe + site1_rva;
        if (memcmp(site, site1_expected, sizeof(site1_expected)) == 0) {
            BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (stub != NULL) {
                int k = 0;
                stub[k++] = 0x3B; stub[k++] = 0x51; stub[k++] = 0x20; // cmp edx, [rcx+0x20]
                stub[k++] = 0x7C; int jl_pos = k++;                   // jl skip
                stub[k++] = 0x49; stub[k++] = 0x3B; stub[k++] = 0xC8; // cmp rcx, r8
                stub[k++] = 0x74; int je1_pos = k++;                  // je skip
                stub[k++] = 0x48; stub[k++] = 0x83; stub[k++] = 0x79; stub[k++] = 0x38; stub[k++] = 0x00; // cmp qword ptr [rcx+0x38], 0
                stub[k++] = 0x74; int je2_pos = k++;                  // je skip
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x3AB7B53); k += 8;
                stub[jl_pos]  = (BYTE)(k - (jl_pos + 1));
                stub[je1_pos] = (BYTE)(k - (je1_pos + 1));
                stub[je2_pos] = (BYTE)(k - (je2_pos + 1));
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x3AB7F64); k += 8;

                DWORD old = 0;
                if (VirtualProtect(stub, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(site1_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    site[0] = 0x49; site[1] = 0xBB;
                    *(void **)(site + 2) = (void *)stub;
                    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
                    for (size_t i = 13; i < sizeof(site1_expected); i++) {
                        site[i] = 0x90;
                    }
                    VirtualProtect(site, sizeof(site1_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), stub, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(site1_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "partset-null-guard: hooked 0x3ab7b41 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(stub, 0, MEM_RELEASE);
                }
            }
        }
    }

    // Site 2: PartSet caller #6 (0x49C2C63, 16B) — guard NULL [rax + 0x10].
    static const DWORD site2_rva = 0x49C2C63;
    static const BYTE site2_expected[] = {
        0x48, 0x8B, 0x48, 0x10,
        0x48, 0x81, 0xC1, 0x98, 0x14, 0x00, 0x00,
        0xE8, 0xCD, 0xEC, 0x77, 0xFB
    };
    if (is_rva_in_exe_image(exe, site2_rva, sizeof(site2_expected)) &&
        is_rva_in_exe_image(exe, 0x49C2C73, 1) &&
        is_rva_in_exe_image(exe, 0x49C3929, 1) &&
        is_rva_in_exe_image(exe, 0x141940, 16)) {
        BYTE *site = (BYTE *)exe + site2_rva;
        if (memcmp(site, site2_expected, sizeof(site2_expected)) == 0) {
            BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (stub != NULL) {
                int k = 0;
                stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0x48; stub[k++] = 0x10; // mov rcx, [rax+0x10]
                stub[k++] = 0x48; stub[k++] = 0x85; stub[k++] = 0xC9;                   // test rcx, rcx
                stub[k++] = 0x74; int jz_pos = k++;                                     // jz skip
                stub[k++] = 0x48; stub[k++] = 0x81; stub[k++] = 0xC1;
                stub[k++] = 0x98; stub[k++] = 0x14; stub[k++] = 0x00; stub[k++] = 0x00; // add rcx, 0x1498
                stub[k++] = 0x49; stub[k++] = 0xBB;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x141940); k += 8;
                stub[k++] = 0x41; stub[k++] = 0xFF; stub[k++] = 0xD3;                   // call r11
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x49C2C73); k += 8;
                stub[jz_pos] = (BYTE)(k - (jz_pos + 1));
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x49C3929); k += 8;

                DWORD old = 0;
                if (VirtualProtect(stub, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(site2_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    site[0] = 0x49; site[1] = 0xBB;
                    *(void **)(site + 2) = (void *)stub;
                    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
                    for (size_t i = 13; i < sizeof(site2_expected); i++) {
                        site[i] = 0x90;
                    }
                    VirtualProtect(site, sizeof(site2_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), stub, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(site2_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "partset-null-guard: hooked 0x49c2c63 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(stub, 0, MEM_RELEASE);
                }
            }
        }
    }

    // Site 3: refstr_assign (0x4F17610, 12B) — block NULL+offset src pointers across LoadPartSet.
    static const DWORD site3_rva = 0x4F17610;
    static const BYTE site3_expected[] = {
        0x40, 0x53, 0x48, 0x83, 0xEC, 0x20, 0x48, 0x8B, 0x02, 0x48, 0x8B, 0xD9
    };
    if (is_rva_in_exe_image(exe, site3_rva, sizeof(site3_expected))) {
        BYTE *site = (BYTE *)exe + site3_rva;
        if (memcmp(site, site3_expected, sizeof(site3_expected)) == 0) {
            BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (trampoline != NULL) {
                int k = 0;
                memcpy(trampoline + k, site3_expected, sizeof(site3_expected));
                k += (int)sizeof(site3_expected);
                trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
                memset(trampoline + k, 0, 4); k += 4;
                *(void **)(trampoline + k) = (void *)(site + sizeof(site3_expected)); k += 8;

                DWORD old = 0;
                if (VirtualProtect(trampoline, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(site3_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    g_orig_refstr_assign = (void *(__fastcall *)(void *, const void *))trampoline;
                    site[0] = 0x48; site[1] = 0xB8;
                    *(void **)(site + 2) = (void *)hook_refstr_assign;
                    site[10] = 0xFF; site[11] = 0xE0;
                    VirtualProtect(site, sizeof(site3_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(site3_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "partset-null-guard: hooked 0x4f17610 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(trampoline, 0, MEM_RELEASE);
                }
            }
        }
    }

    // Site 4: Booster reward popup NULL CItem* guard (0x49BC2E5, 14B).
    // 0x49BC2DD sets ZF from [rsp+0x5d8]; 0x49BC2EB dereferences [rdx] without checking rdx != NULL
    // even though caller 0x34CA65F handles NULL and callee 0x49BBC30 checks test rdx, rdx.
    static const DWORD site4_rva = 0x49BC2E5;
    static const BYTE site4_expected[] = {
        0x0F, 0x84, 0xF3, 0x00, 0x00, 0x00, // je 0x49bc3de
        0x48, 0x8B, 0x02,                   // mov rax, [rdx]
        0xBA, 0x01, 0x00, 0x00, 0x00        // mov edx, 1
    };
    if (is_rva_in_exe_image(exe, site4_rva, sizeof(site4_expected)) &&
        is_rva_in_exe_image(exe, 0x49BC2F3, 1) &&
        is_rva_in_exe_image(exe, 0x49BC3DE, 1)) {
        BYTE *site = (BYTE *)exe + site4_rva;
        if (memcmp(site, site4_expected, sizeof(site4_expected)) == 0) {
            BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (stub != NULL) {
                int k = 0;
                stub[k++] = 0x74; int je1_pos = k++;                                    // je skip (ZF from cmp [rsp+0x5d8], 0)
                stub[k++] = 0x48; stub[k++] = 0x85; stub[k++] = 0xD2;                   // test rdx, rdx
                stub[k++] = 0x74; int je2_pos = k++;                                    // je skip (NULL CItem*)
                stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0x02;                   // mov rax, [rdx]
                stub[k++] = 0xBA; stub[k++] = 0x01; stub[k++] = 0x00; stub[k++] = 0x00; stub[k++] = 0x00; // mov edx, 1
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x49BC2F3); k += 8;
                stub[je1_pos] = (BYTE)(k - (je1_pos + 1));
                stub[je2_pos] = (BYTE)(k - (je2_pos + 1));
                stub[k++] = 0xFF; stub[k++] = 0x25;
                memset(stub + k, 0, 4); k += 4;
                *(void **)(stub + k) = (void *)((BYTE *)exe + 0x49BC3DE); k += 8;

                DWORD old = 0;
                if (VirtualProtect(stub, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(site4_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    site[0] = 0x49; site[1] = 0xBB;
                    *(void **)(site + 2) = (void *)stub;
                    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
                    for (size_t i = 13; i < sizeof(site4_expected); i++) {
                        site[i] = 0x90;
                    }
                    VirtualProtect(site, sizeof(site4_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), stub, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(site4_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "partset-null-guard: hooked 0x49bc2e5 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(stub, 0, MEM_RELEASE);
                }
            }
        }
    }
}

static void crash_log_printf(const char *fmt, ...)
{
    if (g_log == NULL) {
        return;
    }
    int locked = TryEnterCriticalSection(&g_cs);
    va_list args;
    va_start(args, fmt);
    vfprintf(g_log, fmt, args);
    va_end(args);
    fflush(g_log);
    if (locked) {
        LeaveCriticalSection(&g_cs);
    }
}

static void crash_log_stack(const char *tag)
{
    if (g_log == NULL) {
        return;
    }
    void *frames[32];
    USHORT n = RtlCaptureStackBackTrace(0, 32, frames, NULL);
    crash_log_printf("--- crash-stack(%s) ---\n", tag);
    for (USHORT i = 0; i < n; i++) {
        HMODULE mod = NULL;
        char name[MAX_PATH] = "?";
        if (GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                                   GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                               (LPCSTR)frames[i], &mod) &&
            mod != NULL) {
            GetModuleFileNameA(mod, name, MAX_PATH);
        }
        crash_log_printf("  #%u %p %s+0x%llX\n", (unsigned)i, frames[i], name,
                         (unsigned long long)((BYTE *)frames[i] - (BYTE *)mod));
    }
}

static LONG (WINAPI *g_orig_stack_trace_exception_filter)(EXCEPTION_POINTERS *ep) = NULL;
static void (__fastcall *g_orig_crt_doexit)(int code, int quick, int retcaller) = NULL;

static LONG WINAPI hook_stack_trace_exception_filter(EXCEPTION_POINTERS *ep)
{
    if (ep != NULL && ep->ExceptionRecord != NULL) {
        EXCEPTION_RECORD *er = ep->ExceptionRecord;
        HMODULE mod = NULL;
        char name[MAX_PATH] = "?";
        if (GetModuleHandleExA(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                                   GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                               (LPCSTR)er->ExceptionAddress, &mod) &&
            mod != NULL) {
            GetModuleFileNameA(mod, name, MAX_PATH);
        }
        ULONG64 info0 = er->NumberParameters >= 1 ? (ULONG64)er->ExceptionInformation[0] : 0ULL;
        ULONG64 info1 = er->NumberParameters >= 2 ? (ULONG64)er->ExceptionInformation[1] : 0ULL;
        crash_log_printf("fatal-exception: code=0x%08lX addr=%p (%s+0x%llX) params=%lu info0=0x%llX info1=0x%llX\n",
                         (unsigned long)er->ExceptionCode,
                         er->ExceptionAddress,
                         name,
                         (unsigned long long)((BYTE *)er->ExceptionAddress - (BYTE *)mod),
                         (unsigned long)er->NumberParameters,
                         (unsigned long long)info0,
                         (unsigned long long)info1);
        if (ep->ContextRecord != NULL) {
            CONTEXT *ctx = ep->ContextRecord;
            crash_log_printf("fatal-regs: rip=%016llX rsp=%016llX rbp=%016llX rax=%016llX rcx=%016llX rdx=%016llX rbx=%016llX rsi=%016llX rdi=%016llX\n",
                             (unsigned long long)ctx->Rip,
                             (unsigned long long)ctx->Rsp,
                             (unsigned long long)ctx->Rbp,
                             (unsigned long long)ctx->Rax,
                             (unsigned long long)ctx->Rcx,
                             (unsigned long long)ctx->Rdx,
                             (unsigned long long)ctx->Rbx,
                             (unsigned long long)ctx->Rsi,
                             (unsigned long long)ctx->Rdi);
        }
        crash_log_stack("fatal_exception");
    }
    return g_orig_stack_trace_exception_filter != NULL
        ? g_orig_stack_trace_exception_filter(ep)
        : EXCEPTION_EXECUTE_HANDLER;
}

static void __fastcall hook_crt_doexit(int code, int quick, int retcaller)
{
    if (code != 0) {
        crash_log_printf("crt-doexit: code=0x%08X quick=%d ret=%d caller=%p\n",
                         (unsigned int)code, quick, retcaller, _ReturnAddress());
        crash_log_stack("crt_doexit");
    }
    if (g_orig_crt_doexit != NULL) {
        g_orig_crt_doexit(code, quick, retcaller);
    }
}

static void patch_crash_diagnostics(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }

    // Hook 1: StackTraceExceptionFilter (RVA 0x3919240, 18B -> resume 0x3919252).
    static const DWORD ef_rva = 0x3919240;
    static const BYTE ef_expected[] = {
        0x48, 0x8B, 0xC4, 0x55, 0x57, 0x41, 0x56,
        0x48, 0x8D, 0x68, 0x98,
        0x48, 0x81, 0xEC, 0x50, 0x01, 0x00, 0x00
    };
    if (is_rva_in_exe_image(exe, ef_rva, sizeof(ef_expected))) {
        BYTE *site = (BYTE *)exe + ef_rva;
        if (memcmp(site, ef_expected, sizeof(ef_expected)) == 0) {
            BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (trampoline != NULL) {
                int k = 0;
                memcpy(trampoline + k, ef_expected, sizeof(ef_expected));
                k += (int)sizeof(ef_expected);
                trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
                memset(trampoline + k, 0, 4); k += 4;
                *(void **)(trampoline + k) = (void *)(site + sizeof(ef_expected)); k += 8;

                DWORD old = 0;
                if (VirtualProtect(trampoline, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(ef_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    g_orig_stack_trace_exception_filter = (LONG (WINAPI *)(EXCEPTION_POINTERS *))trampoline;
                    site[0] = 0x49; site[1] = 0xBB;
                    *(void **)(site + 2) = (void *)hook_stack_trace_exception_filter;
                    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
                    for (size_t i = 13; i < sizeof(ef_expected); i++) {
                        site[i] = 0x90;
                    }
                    VirtualProtect(site, sizeof(ef_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(ef_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "crash-diag: hooked 0x3919240 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(trampoline, 0, MEM_RELEASE);
                }
            }
        }
    }

    // Hook 2: CRT doexit (RVA 0x6087360, 14B -> resume 0x608736E).
    static const DWORD de_rva = 0x6087360;
    static const BYTE de_expected[] = {
        0x48, 0x89, 0x5C, 0x24, 0x08,
        0x44, 0x89, 0x44, 0x24, 0x18,
        0x89, 0x54, 0x24, 0x10
    };
    if (is_rva_in_exe_image(exe, de_rva, sizeof(de_expected))) {
        BYTE *site = (BYTE *)exe + de_rva;
        if (memcmp(site, de_expected, sizeof(de_expected)) == 0) {
            BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
            if (trampoline != NULL) {
                int k = 0;
                memcpy(trampoline + k, de_expected, sizeof(de_expected));
                k += (int)sizeof(de_expected);
                trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
                memset(trampoline + k, 0, 4); k += 4;
                *(void **)(trampoline + k) = (void *)(site + sizeof(de_expected)); k += 8;

                DWORD old = 0;
                if (VirtualProtect(trampoline, 64, PAGE_EXECUTE_READ, &old) &&
                    VirtualProtect(site, sizeof(de_expected), PAGE_EXECUTE_READWRITE, &old)) {
                    g_orig_crt_doexit = (void (__fastcall *)(int, int, int))trampoline;
                    site[0] = 0x49; site[1] = 0xBB;
                    *(void **)(site + 2) = (void *)hook_crt_doexit;
                    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
                    site[13] = 0x90;
                    VirtualProtect(site, sizeof(de_expected), old, &old);
                    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
                    FlushInstructionCache(GetCurrentProcess(), site, sizeof(de_expected));
                    if (g_log != NULL) {
                        EnterCriticalSection(&g_cs);
                        fprintf(g_log, "crash-diag: hooked 0x6087360 at %p\n", (void *)site);
                        fflush(g_log);
                        LeaveCriticalSection(&g_cs);
                    }
                } else {
                    VirtualFree(trampoline, 0, MEM_RELEASE);
                }
            }
        }
    }
}

typedef int (WINAPI *fn_MultiByteToWideChar)(UINT, DWORD, LPCCH, int, LPWSTR, int);
static fn_MultiByteToWideChar g_orig_dfo_mb2wc = NULL;

static int is_strict_cjk_utf8(const char *s, int cb)
{
    int len = 0;
    int has_cjk3 = 0;
    if (s == NULL || cb == 0) {
        return 0;
    }
    if (cb < 0) {
        while (s[len] != '\0') {
            len++;
            if (len > 4096) {
                return 0;
            }
        }
    } else {
        len = cb;
    }
    for (int i = 0; i < len; i++) {
        unsigned char u = (unsigned char)s[i];
        if (u < 0x80) {
            continue;
        }
        if ((u >= 0xE3 && u <= 0xE9) || u == 0xEF) {
            if (i + 2 >= len) {
                return 0;
            }
            unsigned char b1 = (unsigned char)s[i + 1];
            unsigned char b2 = (unsigned char)s[i + 2];
            if ((b1 & 0xC0) != 0x80 || (b2 & 0xC0) != 0x80) {
                return 0;
            }
            has_cjk3 = 1;
            i += 2;
            continue;
        }
        if ((u >= 0xE1 && u <= 0xEC) || u == 0xEE) {
            if (i + 2 >= len) {
                return 0;
            }
            unsigned char b1 = (unsigned char)s[i + 1];
            unsigned char b2 = (unsigned char)s[i + 2];
            if ((b1 & 0xC0) != 0x80 || (b2 & 0xC0) != 0x80) {
                return 0;
            }
            i += 2;
            continue;
        }
        if (u == 0xED) {
            if (i + 2 >= len) {
                return 0;
            }
            unsigned char b1 = (unsigned char)s[i + 1];
            unsigned char b2 = (unsigned char)s[i + 2];
            if (b1 >= 0xA0 || (b1 & 0xC0) != 0x80 || (b2 & 0xC0) != 0x80) {
                return 0;
            }
            i += 2;
            continue;
        }
        return 0;
    }
    return has_cjk3;
}

static volatile LONG g_utf8_log_cnt = 0;
static volatile LONG g_utf8_miss_cnt = 0;

static int WINAPI hook_dfo_MultiByteToWideChar(UINT cp, DWORD flags, LPCCH src, int cb, LPWSTR dst, int cch)
{
    if ((cp == 437 || cp == 1252 || cp == CP_ACP || cp == CP_OEMCP) &&
        src != NULL && cb != 0) {
        if (is_strict_cjk_utf8(src, cb)) {
            int r = g_orig_dfo_mb2wc(CP_UTF8, MB_ERR_INVALID_CHARS, src, cb, dst, cch);
            if (r > 0) {
                if (g_log != NULL && InterlockedIncrement(&g_utf8_log_cnt) <= 8) {
                    EnterCriticalSection(&g_cs);
                    fprintf(g_log, "channel-utf8: hit cp=%u cb=%d r=%d\n", cp, cb, r);
                    fflush(g_log);
                    LeaveCriticalSection(&g_cs);
                }
                return r;
            }
        } else if (cp == 437 && g_log != NULL && InterlockedCompareExchange(&g_utf8_miss_cnt, 0, 0) < 8) {
            int scan = (cb < 0) ? 64 : (cb < 64 ? cb : 64);
            int has_hi = 0;
            int actual = 0;
            for (int i = 0; i < scan; i++) {
                if (cb < 0 && src[i] == '\0') {
                    break;
                }
                actual++;
                if ((unsigned char)src[i] >= 0x80) {
                    has_hi = 1;
                }
            }
            if (has_hi && InterlockedIncrement(&g_utf8_miss_cnt) <= 8) {
                char hex[64];
                int hpos = 0;
                int dump = actual < 16 ? actual : 16;
                for (int i = 0; i < dump && hpos + 3 < (int)sizeof(hex); i++) {
                    hpos += sprintf(hex + hpos, "%02X ", (unsigned char)src[i]);
                }
                if (hpos > 0) {
                    hex[hpos - 1] = '\0';
                } else {
                    hex[0] = '\0';
                }
                EnterCriticalSection(&g_cs);
                fprintf(g_log, "channel-utf8: miss cp=%u cb=%d hex=%s\n", cp, cb, hex);
                fflush(g_log);
                LeaveCriticalSection(&g_cs);
            }
        }
    }
    return g_orig_dfo_mb2wc(cp, flags, src, cb, dst, cch);
}

static void patch_channel_utf8_mb2wc(void)
{
    int ok = install_x64_trampoline(
        "kernelbase.dll",
        "MultiByteToWideChar",
        (void *)hook_dfo_MultiByteToWideChar,
        (void **)&g_orig_dfo_mb2wc,
        0
    );
    const char *which = "kernelbase.dll";
    if (!ok) {
        ok = install_x64_trampoline(
            "kernel32.dll",
            "MultiByteToWideChar",
            (void *)hook_dfo_MultiByteToWideChar,
            (void **)&g_orig_dfo_mb2wc,
            0
        );
        which = "kernel32.dll";
    }
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        if (ok) {
            fprintf(g_log, "channel-utf8: trampoline hooked %s!MultiByteToWideChar (orig=%p)\n",
                    which, (void *)g_orig_dfo_mb2wc);
        } else {
            fprintf(g_log, "channel-utf8: FAILED to trampoline hook MultiByteToWideChar\n");
        }
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// CNSelectChannelModule::AutoSelectChannel (RVA 0x3701FE0):
// Only skip the 6x3000ms retry loop when NOT connected (cold startup into
// channel select). During an in-game channel switch (ch 71/72/90 or any other
// channel), tryAutoConnecting() has already opened the TCP socket to the target
// channel and is waiting for NOTI 1 -> CMD 1554 -> ACK 1; forcing tryCount_ = 6
// while connected causes AutoSelectChannel() to emit CMD 3 (seq=0, old key) and
// call CNGameSocket::Disconnect(), aborting the channel switch.
static void (__fastcall *g_orig_auto_select_channel)(void *self) = NULL;
static void *(__fastcall *g_asc_get_game_socket)(void) = NULL;
static BYTE (__fastcall *g_asc_is_connected)(void *sock) = NULL;

static void __fastcall hook_auto_select_channel(void *self)
{
    void *sock = g_asc_get_game_socket != NULL ? g_asc_get_game_socket() : NULL;
    BYTE connected = (sock != NULL && g_asc_is_connected != NULL) ? g_asc_is_connected(sock) : 0;
    if (!connected && self != NULL) {
        int *try_count = (int *)((BYTE *)self + 0xA0);
        if (*try_count < 6) {
            *try_count = 6;
        }
    }
    if (g_orig_auto_select_channel != NULL) {
        g_orig_auto_select_channel(self);
    }
}

static void patch_fast_channel_select_hook(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const DWORD site_rva = 0x3701FE0;
    static const DWORD resume_rva = 0x3701FEF;
    static const BYTE expected_site[] = {
        0x40, 0x57, 0x48, 0x83, 0xEC, 0x40,
        0x48, 0xC7, 0x44, 0x24, 0x30, 0xFE, 0xFF, 0xFF, 0xFF
    };
    if (!is_rva_in_exe_image(exe, site_rva, sizeof(expected_site)) ||
        !is_rva_in_exe_image(exe, 0x4E6BAF0, 16) ||
        !is_rva_in_exe_image(exe, 0x4E6BE80, 16)) {
        return;
    }
    BYTE *site = (BYTE *)exe + site_rva;
    if (memcmp(site, expected_site, sizeof(expected_site)) != 0) {
        return;
    }
    BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (trampoline == NULL) {
        return;
    }
    int k = 0;
    memcpy(trampoline + k, expected_site, sizeof(expected_site));
    k += (int)sizeof(expected_site);
    trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
    memset(trampoline + k, 0, 4); k += 4;
    *(void **)(trampoline + k) = (void *)((BYTE *)exe + resume_rva); k += 8;

    DWORD old = 0;
    if (!VirtualProtect(trampoline, 64, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(site, sizeof(expected_site), PAGE_EXECUTE_READWRITE, &old)) {
        VirtualFree(trampoline, 0, MEM_RELEASE);
        return;
    }
    g_orig_auto_select_channel = (void (__fastcall *)(void *))trampoline;
    g_asc_get_game_socket = (void *(__fastcall *)(void))((BYTE *)exe + 0x4E6BAF0);
    g_asc_is_connected = (BYTE (__fastcall *)(void *))((BYTE *)exe + 0x4E6BE80);

    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = (void *)hook_auto_select_channel;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    site[13] = 0x90; site[14] = 0x90;
    VirtualProtect(site, sizeof(expected_site), old, &old);
    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
    FlushInstructionCache(GetCurrentProcess(), site, sizeof(expected_site));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "fast-channel-select: hooked AutoSelectChannel 0x3701fe0 at %p\n", (void *)site);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// ---- Return-to-town hooks for special channels (Avatar Market 70, Arena 8/13) ----
// When entering a special channel via CSelectChannelWindow2017, DFO.exe's
// CNSelectChannelSocket::connectChannel (RVA 0x34374E0) unconditionally overwrites
// prevChannelIP/Port (RVA 0x976DB48 / 0x976DB4C) with that special channel.
// Clicking Return to Town calls CNSelectChannelSocket::setPermitReturnToPrev(true)
// (RVA 0x343A830) and reconnects to prevChannelIP/Port, which would loop back into
// the special channel unless we restore the last normal town channel (or look up
// a normal channel via MatchChannelMoveManager::findChannelByType).
typedef BYTE (__fastcall *connect_channel_fn)(void *self, DWORD ip, WORD port);
typedef void (__fastcall *set_permit_return_prev_fn)(void *self, BYTE permit);

static BYTE *g_rtt_exe = NULL;
static connect_channel_fn g_orig_connect_channel = NULL;
static set_permit_return_prev_fn g_orig_set_permit_return_to_prev = NULL;
static void *(__fastcall *g_rtt_ch_mgr_get)(void) = NULL;
static void *(__fastcall *g_rtt_ch_mgr_find)(void *mgr, DWORD ip, WORD port) = NULL;
static void *(__fastcall *g_rtt_match_mgr_get)(void) = NULL;
static void *(__fastcall *g_rtt_match_find_by_type)(void *mgr, int chType) = NULL;
static DWORD g_last_normal_ch_ip = 0;
static WORD g_last_normal_ch_port = 0;

static int is_normal_town_channel_type(int t)
{
    return (t == 22 || t == 1 || t == 0);
}

static int lookup_channel_type_by_addr(DWORD ip, WORD port)
{
    if (ip == 0 || port == 0 || g_rtt_ch_mgr_get == NULL || g_rtt_ch_mgr_find == NULL) {
        return -1;
    }
    void *mgr = g_rtt_ch_mgr_get();
    if (mgr == NULL) {
        return -1;
    }
    void *ch = g_rtt_ch_mgr_find(mgr, ip, port);
    if (ch == NULL) {
        return -1;
    }
    void **vt = *(void ***)ch;
    if (vt == NULL || vt[0x168 / 8] == NULL) {
        return -1;
    }
    return ((int (__fastcall *)(void *))vt[0x168 / 8])(ch);
}

static BYTE __fastcall hook_connect_channel(void *self, DWORD ip, WORD port)
{
    int t = lookup_channel_type_by_addr(ip, port);
    if (is_normal_town_channel_type(t)) {
        g_last_normal_ch_ip = ip;
        g_last_normal_ch_port = port;
    }
    if (g_orig_connect_channel != NULL) {
        return g_orig_connect_channel(self, ip, port);
    }
    return 0;
}

static void __fastcall hook_set_permit_return_to_prev(void *self, BYTE permit)
{
    if (permit != 0 && g_rtt_exe != NULL) {
        DWORD *prev_ip_ptr = (DWORD *)(g_rtt_exe + 0x976DB48);
        WORD *prev_port_ptr = (WORD *)(g_rtt_exe + 0x976DB4C);
        DWORD prev_ip = *prev_ip_ptr;
        WORD prev_port = *prev_port_ptr;
        int prev_type = lookup_channel_type_by_addr(prev_ip, prev_port);
        if (!is_normal_town_channel_type(prev_type)) {
            DWORD fb_ip = g_last_normal_ch_ip;
            WORD fb_port = g_last_normal_ch_port;
            if ((fb_ip == 0 || fb_port == 0) && g_rtt_match_mgr_get != NULL && g_rtt_match_find_by_type != NULL) {
                void *mm = g_rtt_match_mgr_get();
                if (mm != NULL) {
                    static const int fallback_types[] = { 22, 1, 0 };
                    for (int i = 0; i < 3; i++) {
                        void *ch = g_rtt_match_find_by_type(mm, fallback_types[i]);
                        if (ch != NULL) {
                            void **vt = *(void ***)ch;
                            if (vt != NULL && vt[0x1F8 / 8] != NULL && vt[0x200 / 8] != NULL) {
                                fb_ip = ((DWORD (__fastcall *)(void *))vt[0x1F8 / 8])(ch);
                                fb_port = ((WORD (__fastcall *)(void *))vt[0x200 / 8])(ch);
                                if (fb_ip != 0 && fb_port != 0) {
                                    break;
                                }
                            }
                        }
                    }
                }
            }
            if (fb_ip != 0 && fb_port != 0) {
                *prev_ip_ptr = fb_ip;
                *prev_port_ptr = fb_port;
                if (g_log != NULL) {
                    EnterCriticalSection(&g_cs);
                    fprintf(g_log, "return-to-town: redirected prev channel type=%d (%u.%u.%u.%u:%u) -> (%u.%u.%u.%u:%u)\n",
                            prev_type,
                            prev_ip & 0xFF, (prev_ip >> 8) & 0xFF, (prev_ip >> 16) & 0xFF, (prev_ip >> 24) & 0xFF, (unsigned)prev_port,
                            fb_ip & 0xFF, (fb_ip >> 8) & 0xFF, (fb_ip >> 16) & 0xFF, (fb_ip >> 24) & 0xFF, (unsigned)fb_port);
                    fflush(g_log);
                    LeaveCriticalSection(&g_cs);
                }
            }
        }
    }
    if (g_orig_set_permit_return_to_prev != NULL) {
        g_orig_set_permit_return_to_prev(self, permit);
    }
}

static void *install_rtt_trampoline(BYTE *site, const BYTE *expected, size_t len, BYTE *resume, void *hook_fn)
{
    if (len < 13 || memcmp(site, expected, len) != 0) {
        return NULL;
    }
    BYTE *trampoline = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (trampoline == NULL) {
        return NULL;
    }
    int k = 0;
    memcpy(trampoline + k, expected, len);
    k += (int)len;
    trampoline[k++] = 0xFF; trampoline[k++] = 0x25;
    memset(trampoline + k, 0, 4); k += 4;
    *(void **)(trampoline + k) = (void *)resume; k += 8;

    DWORD old_tr = 0;
    DWORD old_site = 0;
    if (!VirtualProtect(trampoline, 64, PAGE_EXECUTE_READ, &old_tr) ||
        !VirtualProtect(site, len, PAGE_EXECUTE_READWRITE, &old_site)) {
        VirtualFree(trampoline, 0, MEM_RELEASE);
        return NULL;
    }
    site[0] = 0x49; site[1] = 0xBB;
    *(void **)(site + 2) = hook_fn;
    site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3;
    for (size_t i = 13; i < len; i++) {
        site[i] = 0x90;
    }
    VirtualProtect(site, len, old_site, &old_site);
    FlushInstructionCache(GetCurrentProcess(), trampoline, 64);
    FlushInstructionCache(GetCurrentProcess(), site, len);
    return (void *)trampoline;
}

static void patch_return_to_town_hooks(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const DWORD connect_site_rva = 0x34374E0;
    static const DWORD connect_resume_rva = 0x34374F1;
    static const BYTE connect_expected[] = {
        0x40, 0x55, 0x56, 0x57,
        0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57,
        0x48, 0x8D, 0x6C, 0x24, 0xD9
    };
    static const DWORD permit_site_rva = 0x343A830;
    static const DWORD permit_resume_rva = 0x343A83F;
    static const BYTE permit_expected[] = {
        0x48, 0x8B, 0xC4,
        0x57,
        0x41, 0x56, 0x41, 0x57,
        0x48, 0x81, 0xEC, 0x80, 0x00, 0x00, 0x00
    };
    if (!is_rva_in_exe_image(exe, 0x976DB48, 8) ||
        !is_rva_in_exe_image(exe, 0x2FFDBA0, 16) ||
        !is_rva_in_exe_image(exe, 0x2FFCE40, 16) ||
        !is_rva_in_exe_image(exe, 0x279AE50, 16) ||
        !is_rva_in_exe_image(exe, 0x2799540, 16) ||
        !is_rva_in_exe_image(exe, connect_site_rva, sizeof(connect_expected)) ||
        !is_rva_in_exe_image(exe, permit_site_rva, sizeof(permit_expected))) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "return-to-town: RVA bounds check failed\n");
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return;
    }
    g_rtt_exe = (BYTE *)exe;
    g_rtt_ch_mgr_get = (void *(__fastcall *)(void))((BYTE *)exe + 0x2FFDBA0);
    g_rtt_ch_mgr_find = (void *(__fastcall *)(void *, DWORD, WORD))((BYTE *)exe + 0x2FFCE40);
    g_rtt_match_mgr_get = (void *(__fastcall *)(void))((BYTE *)exe + 0x279AE50);
    g_rtt_match_find_by_type = (void *(__fastcall *)(void *, int))((BYTE *)exe + 0x2799540);

    g_orig_connect_channel = (connect_channel_fn)install_rtt_trampoline(
        (BYTE *)exe + connect_site_rva,
        connect_expected,
        sizeof(connect_expected),
        (BYTE *)exe + connect_resume_rva,
        (void *)hook_connect_channel);
    g_orig_set_permit_return_to_prev = (set_permit_return_prev_fn)install_rtt_trampoline(
        (BYTE *)exe + permit_site_rva,
        permit_expected,
        sizeof(permit_expected),
        (BYTE *)exe + permit_resume_rva,
        (void *)hook_set_permit_return_to_prev);

    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "return-to-town: hooked connectChannel=%p setPermitReturnToPrev=%p\n",
                (void *)g_orig_connect_channel, (void *)g_orig_set_permit_return_to_prev);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// ---- 全局怪物血量自定义热重载钩子（任意难度 0..255）----
// 实测依据（US100 DFO.exe）：
//   * NOTI 28 / NOTI 29 不携带怪物 HP，怪物血量由客户端本地计算；
//   * NOTI 28 通过 0x344C590 将原始难度值 (0..255) 写入全局 CSecurityInt @ 0x976E290；
//   * 0x3DE0D40 (CMonster::SetStatus) 完成基础血量初始化（涵盖普通怪与召唤怪）；
//   * 0x3B580C0 (CDungeon::PostAddActor) 在 AddMonsterToRoom(0x3B574A9) 与 AddAIMonster(0x3B62DB4)
//     尾部被调用，此时阵营(Team)、品级(Rank/Boss/Champion)均已确定；
//   * 0x4F1F6C0 (EncryptHP64) + 0x3DE5C30 (SetHPMax) 与 vtable[+0xAE8] (SetHP) 均在
//     CMonster 与 CAICharacter 上通用。
#define HP_GLOBAL_DIFF_RVA          0x976E290u
#define HP_MONSTER_SET_STATUS_RVA   0x3DE0D40u
#define HP_MONSTER_SET_STATUS_RES   0x3DE0D50u
#define HP_POST_ADD_ACTOR_RVA       0x3B580C0u
#define HP_POST_ADD_ACTOR_RES       0x3B580CEu
#define HP_FN_ENCRYPT64_RVA         0x4F1F6C0u
#define HP_FN_SET_HP_MAX_RVA        0x3DE5C30u

#define HP_MODE_MULTIPLIER  0
#define HP_MODE_FIXED       1
#define HP_SCOPE_PER_DIFF   0
#define HP_SCOPE_UNIFIED    1
#define HP_CACHE_CAP        256
#define HP_MAX_SAFE_INT64   9000000000000000LL

typedef struct {
    BYTE   present;
    BYTE   enabled;
    BYTE   mode;        // HP_MODE_MULTIPLIER | HP_MODE_FIXED
    double mult[3];     // 0=normal, 1=elite/named/champion, 2=boss
    INT64  fixed_hp[3]; // 0=normal, 1=elite/named/champion, 2=boss
} hp_rule_t;

typedef struct {
    int       enabled;
    int       scope_mode;       // HP_SCOPE_PER_DIFF | HP_SCOPE_UNIFIED
    int       affect_summons;
    int       affect_ai_enemies;
    INT64     min_hp;
    hp_rule_t default_rule;
    hp_rule_t diff_rules[256];
} hp_config_t;

typedef struct {
    void  *actor;
    INT64  base_hp;
    INT64  applied_hp;
} hp_cache_entry_t;

typedef void (__fastcall *fn_hp_monster_set_status)(void *mon, int level, void *script_name);
typedef void (__fastcall *fn_hp_post_add_actor)(void *dungeon, void *actor);
typedef void (__fastcall *fn_hp_encrypt64)(const INT64 *plain, void *out_enc12);
typedef void (__fastcall *fn_hp_set_max)(void *actor, const void *enc12, BYTE recalc, BYTE sync_hp);
typedef int  (__fastcall *fn_hp_get_team)(void *actor);
typedef INT64 (__fastcall *fn_hp_get_hp_max)(void *actor);
typedef void (__fastcall *fn_hp_set_hp)(void *actor, INT64 hp, void *src, BYTE flag);
typedef BYTE (__fastcall *fn_hp_flag_getter)(void *actor);

static BYTE *g_hp_exe = NULL;
static fn_hp_monster_set_status g_orig_hp_set_status = NULL;
static fn_hp_post_add_actor     g_orig_hp_post_add = NULL;
static fn_hp_encrypt64          g_hp_encrypt64 = NULL;
static fn_hp_set_max            g_hp_set_max = NULL;

static CRITICAL_SECTION g_hp_cs;
static volatile LONG g_hp_cs_ready = 0;
static volatile LONG g_hp_hooks_installed = 0;
static volatile LONG g_hp_log_count = 0;

static wchar_t  g_hp_ini_path[1024] = { 0 };
static int      g_hp_ini_path_ready = 0;
static int      g_hp_ini_exists = 0;
static FILETIME g_hp_ini_mtime = { 0, 0 };
static DWORD    g_hp_ini_size_lo = 0;
static DWORD    g_hp_ini_size_hi = 0;

static hp_config_t      g_hp_cfg;
static hp_cache_entry_t g_hp_cache[HP_CACHE_CAP];
static int              g_hp_cache_pos = 0;

static void hp_rule_init_default(hp_rule_t *r)
{
    r->present = 0;
    r->enabled = 1;
    r->mode = HP_MODE_MULTIPLIER;
    r->mult[0] = 1.0;
    r->mult[1] = 1.0;
    r->mult[2] = 1.0;
    r->fixed_hp[0] = 100000;
    r->fixed_hp[1] = 500000;
    r->fixed_hp[2] = 1000000;
}

static void hp_cfg_reset_defaults(hp_config_t *cfg)
{
    memset(cfg, 0, sizeof(*cfg));
    cfg->enabled = 0;
    cfg->scope_mode = HP_SCOPE_PER_DIFF;
    cfg->affect_summons = 1;
    cfg->affect_ai_enemies = 1;
    cfg->min_hp = 1;
    hp_rule_init_default(&cfg->default_rule);
    cfg->default_rule.present = 1;
    for (int i = 0; i < 256; i++) {
        hp_rule_init_default(&cfg->diff_rules[i]);
    }
}

static void hp_ensure_ini_path_locked(void)
{
    if (g_hp_ini_path_ready) {
        return;
    }
    DWORD env_len = GetEnvironmentVariableW(L"US100_GLOBAL_HP_INI", g_hp_ini_path, 1024);
    if (env_len > 0 && env_len < 1024) {
        g_hp_ini_path_ready = 1;
        return;
    }
    DWORD n = GetModuleFileNameW(NULL, g_hp_ini_path, 1024);
    if (n > 0 && n < 1000) {
        wchar_t *slash = wcsrchr(g_hp_ini_path, L'\\');
        if (slash != NULL) {
            wcscpy(slash + 1, L"global_hp.ini");
            g_hp_ini_path_ready = 1;
            return;
        }
    }
    g_hp_ini_path[0] = 0;
    g_hp_ini_path_ready = 1;
}

static void hp_trim_ascii(char *s)
{
    size_t len = strlen(s);
    while (len > 0 && (s[len - 1] == '\r' || s[len - 1] == '\n' ||
                       s[len - 1] == ' ' || s[len - 1] == '\t')) {
        s[--len] = 0;
    }
}

static double hp_clamp_mult(double v)
{
    if (!(v > 0.0)) {
        return 0.001;
    }
    if (v < 0.001) {
        return 0.001;
    }
    if (v > 1000.0) {
        return 1000.0;
    }
    return v;
}

static INT64 hp_clamp_fixed(INT64 v, INT64 min_hp)
{
    INT64 floor_hp = min_hp >= 1 ? min_hp : 1;
    if (v < floor_hp) {
        return floor_hp;
    }
    if (v > HP_MAX_SAFE_INT64) {
        return HP_MAX_SAFE_INT64;
    }
    return v;
}

static void hp_apply_rule_kv(hp_rule_t *r, const char *suffix, const char *val)
{
    r->present = 1;
    if (_stricmp(suffix, "enabled") == 0) {
        r->enabled = (atoi(val) != 0) ? 1 : 0;
    } else if (_stricmp(suffix, "mode") == 0) {
        r->mode = (_stricmp(val, "fixed") == 0) ? HP_MODE_FIXED : HP_MODE_MULTIPLIER;
    } else if (_stricmp(suffix, "normal_mult") == 0) {
        r->mult[0] = hp_clamp_mult(strtod(val, NULL));
    } else if (_stricmp(suffix, "elite_mult") == 0) {
        r->mult[1] = hp_clamp_mult(strtod(val, NULL));
    } else if (_stricmp(suffix, "boss_mult") == 0) {
        r->mult[2] = hp_clamp_mult(strtod(val, NULL));
    } else if (_stricmp(suffix, "normal_fixed") == 0) {
        r->fixed_hp[0] = _strtoi64(val, NULL, 10);
    } else if (_stricmp(suffix, "elite_fixed") == 0) {
        r->fixed_hp[1] = _strtoi64(val, NULL, 10);
    } else if (_stricmp(suffix, "boss_fixed") == 0) {
        r->fixed_hp[2] = _strtoi64(val, NULL, 10);
    }
}

static void hp_reload_config_locked(void)
{
    hp_ensure_ini_path_locked();
    if (g_hp_ini_path[0] == 0) {
        return;
    }
    WIN32_FILE_ATTRIBUTE_DATA fad;
    if (!GetFileAttributesExW(g_hp_ini_path, GetFileExInfoStandard, &fad)) {
        if (g_hp_ini_exists) {
            g_hp_ini_exists = 0;
            g_hp_ini_mtime.dwLowDateTime = 0;
            g_hp_ini_mtime.dwHighDateTime = 0;
            g_hp_ini_size_lo = 0;
            g_hp_ini_size_hi = 0;
            hp_cfg_reset_defaults(&g_hp_cfg);
        }
        return;
    }
    if (g_hp_ini_exists &&
        fad.ftLastWriteTime.dwLowDateTime == g_hp_ini_mtime.dwLowDateTime &&
        fad.ftLastWriteTime.dwHighDateTime == g_hp_ini_mtime.dwHighDateTime &&
        fad.nFileSizeLow == g_hp_ini_size_lo &&
        fad.nFileSizeHigh == g_hp_ini_size_hi) {
        return;
    }
    FILE *f = _wfopen(g_hp_ini_path, L"r");
    if (f == NULL) {
        return;
    }
    hp_config_t next;
    hp_cfg_reset_defaults(&next);
    char line[512];
    while (fgets(line, sizeof(line), f) != NULL) {
        char *p = line;
        // Skip UTF-8 BOM if present
        if ((unsigned char)p[0] == 0xEF && (unsigned char)p[1] == 0xBB && (unsigned char)p[2] == 0xBF) {
            p += 3;
        }
        while (*p == ' ' || *p == '\t') p++;
        if (*p == '#' || *p == ';' || *p == '[' || *p == '\r' || *p == '\n' || *p == 0) {
            continue;
        }
        char *eq = strchr(p, '=');
        if (eq == NULL) {
            continue;
        }
        *eq = 0;
        hp_trim_ascii(p);
        char *val = eq + 1;
        while (*val == ' ' || *val == '\t') val++;
        hp_trim_ascii(val);
        if (_stricmp(p, "enabled") == 0) {
            next.enabled = (atoi(val) != 0) ? 1 : 0;
        } else if (_stricmp(p, "scope_mode") == 0) {
            next.scope_mode = (_stricmp(val, "unified") == 0) ? HP_SCOPE_UNIFIED : HP_SCOPE_PER_DIFF;
        } else if (_stricmp(p, "affect_summons") == 0) {
            next.affect_summons = (atoi(val) != 0) ? 1 : 0;
        } else if (_stricmp(p, "affect_ai_enemies") == 0) {
            next.affect_ai_enemies = (atoi(val) != 0) ? 1 : 0;
        } else if (_stricmp(p, "min_hp") == 0) {
            INT64 mh = _strtoi64(val, NULL, 10);
            if (mh < 1) mh = 1;
            if (mh > HP_MAX_SAFE_INT64) mh = HP_MAX_SAFE_INT64;
            next.min_hp = mh;
        } else if (_strnicmp(p, "default_", 8) == 0) {
            hp_apply_rule_kv(&next.default_rule, p + 8, val);
        } else if (_strnicmp(p, "diff_", 5) == 0) {
            char *endp = NULL;
            long did = strtol(p + 5, &endp, 10);
            if (endp != p + 5 && *endp == '_' && did >= 0 && did < 256) {
                hp_apply_rule_kv(&next.diff_rules[did], endp + 1, val);
            }
        }
    }
    fclose(f);
    // Clamp fixed values against min_hp
    for (int t = 0; t < 3; t++) {
        next.default_rule.fixed_hp[t] = hp_clamp_fixed(next.default_rule.fixed_hp[t], next.min_hp);
    }
    for (int i = 0; i < 256; i++) {
        if (!next.diff_rules[i].present) {
            continue;
        }
        for (int t = 0; t < 3; t++) {
            next.diff_rules[i].fixed_hp[t] = hp_clamp_fixed(next.diff_rules[i].fixed_hp[t], next.min_hp);
        }
    }
    g_hp_cfg = next;
    g_hp_ini_exists = 1;
    g_hp_ini_mtime = fad.ftLastWriteTime;
    g_hp_ini_size_lo = fad.nFileSizeLow;
    g_hp_ini_size_hi = fad.nFileSizeHigh;
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "global-hp: reloaded ini enabled=%d scope=%d summons=%d ai=%d min_hp=%lld\n",
                next.enabled, next.scope_mode, next.affect_summons, next.affect_ai_enemies,
                (long long)next.min_hp);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static int hp_snapshot_config(hp_config_t *out)
{
    if (!g_hp_cs_ready) {
        return 0;
    }
    EnterCriticalSection(&g_hp_cs);
    hp_reload_config_locked();
    *out = g_hp_cfg;
    LeaveCriticalSection(&g_hp_cs);
    return 1;
}

static int hp_cache_find(void *actor, INT64 *out_base, INT64 *out_applied)
{
    int found = 0;
    if (!g_hp_cs_ready) {
        return 0;
    }
    EnterCriticalSection(&g_hp_cs);
    for (int i = 0; i < HP_CACHE_CAP; i++) {
        if (g_hp_cache[i].actor == actor) {
            if (out_base != NULL) *out_base = g_hp_cache[i].base_hp;
            if (out_applied != NULL) *out_applied = g_hp_cache[i].applied_hp;
            found = 1;
            break;
        }
    }
    LeaveCriticalSection(&g_hp_cs);
    return found;
}

static void hp_cache_store(void *actor, INT64 base_hp, INT64 applied_hp)
{
    if (!g_hp_cs_ready || actor == NULL) {
        return;
    }
    EnterCriticalSection(&g_hp_cs);
    for (int i = 0; i < HP_CACHE_CAP; i++) {
        if (g_hp_cache[i].actor == actor) {
            g_hp_cache[i].base_hp = base_hp;
            g_hp_cache[i].applied_hp = applied_hp;
            LeaveCriticalSection(&g_hp_cs);
            return;
        }
    }
    int idx = g_hp_cache_pos % HP_CACHE_CAP;
    g_hp_cache_pos = (idx + 1) % HP_CACHE_CAP;
    g_hp_cache[idx].actor = actor;
    g_hp_cache[idx].base_hp = base_hp;
    g_hp_cache[idx].applied_hp = applied_hp;
    LeaveCriticalSection(&g_hp_cs);
}

static int hp_read_raw_difficulty(void)
{
    if (g_hp_exe == NULL) {
        return 0;
    }
    UINT32 enc = *(volatile UINT32 *)(g_hp_exe + HP_GLOBAL_DIFF_RVA);
    UINT32 raw = (enc ^ 0x1F2A025Cu) - 4u;
    return (int)raw;
}

static const hp_rule_t *hp_resolve_rule(const hp_config_t *cfg, int raw_diff)
{
    if (!cfg->enabled) {
        return NULL;
    }
    const hp_rule_t *r = &cfg->default_rule;
    if (cfg->scope_mode == HP_SCOPE_PER_DIFF && raw_diff >= 0 && raw_diff < 256 &&
        cfg->diff_rules[raw_diff].present) {
        r = &cfg->diff_rules[raw_diff];
    }
    if (!r->enabled) {
        return NULL;
    }
    return r;
}

static INT64 hp_compute_target(const hp_config_t *cfg, const hp_rule_t *rule, int tier, INT64 base_hp)
{
    if (tier < 0) tier = 0;
    if (tier > 2) tier = 2;
    if (rule->mode == HP_MODE_FIXED) {
        return hp_clamp_fixed(rule->fixed_hp[tier], cfg->min_hp);
    }
    double scaled = (double)base_hp * rule->mult[tier];
    double min_d = (double)(cfg->min_hp >= 1 ? cfg->min_hp : 1);
    double max_d = (double)HP_MAX_SAFE_INT64;
    if (scaled < min_d) scaled = min_d;
    if (scaled > max_d) scaled = max_d;
    return (INT64)(scaled + 0.5);
}

static int hp_safe_get_team(void *actor)
{
    __try {
        BYTE *vt = *(BYTE **)actor;
        fn_hp_get_team fn = *(fn_hp_get_team *)(vt + 0x988);
        return fn(actor);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return -1;
    }
}

static INT64 hp_safe_get_max_hp(void *actor)
{
    __try {
        BYTE *vt = *(BYTE **)actor;
        fn_hp_get_hp_max fn = *(fn_hp_get_hp_max *)(vt + 0xAF8);
        return fn(actor);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return -1;
    }
}

static int hp_safe_get_tier(void *actor, int is_ai)
{
    __try {
        BYTE *vt = *(BYTE **)actor;
        fn_hp_flag_getter is_named = *(fn_hp_flag_getter *)(vt + 0x1790);
        fn_hp_flag_getter is_boss  = *(fn_hp_flag_getter *)(vt + 0x1798);
        if (is_boss(actor)) {
            return 2;
        }
        if (!is_ai) {
            INT32 rank = *(INT32 *)((BYTE *)actor + 0x5EB0);
            if (rank == 3 || rank == 8) {
                return 2;
            }
            if (is_named(actor) || rank == 1 || rank == 2 || rank == 6 || rank == 7) {
                return 1;
            }
            return 0;
        }
        if (is_named(actor)) {
            return 1;
        }
        return 0;
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
}

static UINT32 hp_safe_get_type_mask(void *actor)
{
    __try {
        return *(UINT32 *)((BYTE *)actor + 0x1AC);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
}

static int hp_safe_set_actor_hp(void *actor, INT64 target_hp)
{
    __try {
        UINT32 enc[4];
        memset(enc, 0, sizeof(enc));
        g_hp_encrypt64(&target_hp, enc);
        enc[2] = 0;
        g_hp_set_max(actor, enc, 1, 1);
        BYTE *vt = *(BYTE **)actor;
        fn_hp_set_hp set_hp = *(fn_hp_set_hp *)(vt + 0xAE8);
        set_hp(actor, target_hp, NULL, 1);
        return 1;
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
}

static void hp_log_applied(const char *tag, int raw_diff, int tier, INT64 base_hp, INT64 target_hp)
{
    if (g_log == NULL) {
        return;
    }
    if (InterlockedIncrement(&g_hp_log_count) <= 20) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "global-hp[%s]: diff=%d tier=%d base=%lld -> %lld\n",
                tag, raw_diff, tier, (long long)base_hp, (long long)target_hp);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void __fastcall hook_hp_monster_set_status(void *mon, int level, void *script_name)
{
    g_orig_hp_set_status(mon, level, script_name);
    if (mon == NULL || g_hp_exe == NULL || g_hp_encrypt64 == NULL || g_hp_set_max == NULL) {
        return;
    }
    INT64 cur_max = hp_safe_get_max_hp(mon);
    if (cur_max <= 0) {
        return;
    }
    hp_cache_store(mon, cur_max, cur_max);
    hp_config_t cfg;
    if (!hp_snapshot_config(&cfg) || !cfg.enabled || !cfg.affect_summons) {
        return;
    }
    int team = hp_safe_get_team(mon);
    if (team <= 0) {
        return;
    }
    int raw_diff = hp_read_raw_difficulty();
    const hp_rule_t *rule = hp_resolve_rule(&cfg, raw_diff);
    if (rule == NULL) {
        return;
    }
    int tier = hp_safe_get_tier(mon, 0);
    INT64 target_hp = hp_compute_target(&cfg, rule, tier, cur_max);
    if (target_hp != cur_max && hp_safe_set_actor_hp(mon, target_hp)) {
        hp_cache_store(mon, cur_max, target_hp);
        hp_log_applied("set_status", raw_diff, tier, cur_max, target_hp);
    }
}

static void __fastcall hook_hp_post_add_actor(void *dungeon, void *actor)
{
    if (actor == NULL) {
        return;
    }
    g_orig_hp_post_add(dungeon, actor);
    if (g_hp_exe == NULL || g_hp_encrypt64 == NULL || g_hp_set_max == NULL) {
        return;
    }
    INT64 cached_base = 0;
    INT64 cached_applied = 0;
    int has_cache = hp_cache_find(actor, &cached_base, &cached_applied);
    int team = hp_safe_get_team(actor);
    if (team <= 0) {
        // Restore friendly NPCs / allies if SetStatus scaled them before team=0 was assigned.
        if (team == 0 && has_cache && cached_base > 0 && cached_applied != cached_base) {
            if (hp_safe_set_actor_hp(actor, cached_base)) {
                hp_cache_store(actor, cached_base, cached_base);
                hp_log_applied("restore_ally", -1, 0, cached_applied, cached_base);
            }
        }
        return;
    }
    hp_config_t cfg;
    if (!hp_snapshot_config(&cfg)) {
        return;
    }
    UINT32 type_mask = hp_safe_get_type_mask(actor);
    int is_ai = ((type_mask & 0x211u) != 0x211u);
    if (is_ai && !cfg.affect_ai_enemies) {
        return;
    }
    INT64 cur_max = hp_safe_get_max_hp(actor);
    if (cur_max <= 0) {
        return;
    }
    INT64 base_hp = (has_cache && cached_base > 0) ? cached_base : cur_max;
    if (!has_cache) {
        hp_cache_store(actor, base_hp, cur_max);
    }
    if (!cfg.enabled) {
        return;
    }
    int raw_diff = hp_read_raw_difficulty();
    const hp_rule_t *rule = hp_resolve_rule(&cfg, raw_diff);
    if (rule == NULL) {
        return;
    }
    int tier = hp_safe_get_tier(actor, is_ai);
    INT64 target_hp = hp_compute_target(&cfg, rule, tier, base_hp);
    if (target_hp != cur_max && hp_safe_set_actor_hp(actor, target_hp)) {
        hp_cache_store(actor, base_hp, target_hp);
        hp_log_applied(is_ai ? "post_add_ai" : "post_add", raw_diff, tier, base_hp, target_hp);
    }
}

static void patch_global_hp_hooks(void)
{
    if (InterlockedCompareExchange(&g_hp_cs_ready, 1, 0) == 0) {
        InitializeCriticalSection(&g_hp_cs);
        hp_cfg_reset_defaults(&g_hp_cfg);
        memset(g_hp_cache, 0, sizeof(g_hp_cache));
    }
    if (InterlockedCompareExchange(&g_hp_hooks_installed, 1, 0) != 0) {
        return;
    }
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const BYTE exp_set_status[16] = {
        0x48, 0x8B, 0xC4, 0x55, 0x41, 0x54, 0x41, 0x55,
        0x41, 0x56, 0x41, 0x57, 0x48, 0x8D, 0x68, 0xA1
    };
    static const BYTE exp_post_add[14] = {
        0x48, 0x85, 0xD2, 0x0F, 0x84, 0x56, 0x02, 0x00, 0x00,
        0x48, 0x89, 0x4C, 0x24, 0x08
    };
    if (!is_rva_in_exe_image(exe, HP_GLOBAL_DIFF_RVA, 8) ||
        !is_rva_in_exe_image(exe, HP_MONSTER_SET_STATUS_RVA, sizeof(exp_set_status)) ||
        !is_rva_in_exe_image(exe, HP_POST_ADD_ACTOR_RVA, sizeof(exp_post_add)) ||
        !is_rva_in_exe_image(exe, HP_FN_ENCRYPT64_RVA, 16) ||
        !is_rva_in_exe_image(exe, HP_FN_SET_HP_MAX_RVA, 16)) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "global-hp: RVA bounds check failed\n");
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return;
    }
    BYTE *site_ss = (BYTE *)exe + HP_MONSTER_SET_STATUS_RVA;
    BYTE *site_pa = (BYTE *)exe + HP_POST_ADD_ACTOR_RVA;
    if (memcmp(site_ss, exp_set_status, sizeof(exp_set_status)) != 0 ||
        memcmp(site_pa, exp_post_add, sizeof(exp_post_add)) != 0) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "global-hp: prologue mismatch, hooks not installed\n");
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return;
    }

    BYTE *tramp_ss = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    BYTE *tramp_pa = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (tramp_ss == NULL || tramp_pa == NULL) {
        if (tramp_ss != NULL) VirtualFree(tramp_ss, 0, MEM_RELEASE);
        if (tramp_pa != NULL) VirtualFree(tramp_pa, 0, MEM_RELEASE);
        return;
    }

    // Trampoline 1: CMonster::SetStatus (16 bytes verbatim)
    int k = 0;
    memcpy(tramp_ss + k, exp_set_status, sizeof(exp_set_status));
    k += (int)sizeof(exp_set_status);
    tramp_ss[k++] = 0xFF; tramp_ss[k++] = 0x25;
    memset(tramp_ss + k, 0, 4); k += 4;
    *(void **)(tramp_ss + k) = (void *)((BYTE *)exe + HP_MONSTER_SET_STATUS_RES); k += 8;

    // Trampoline 2: PostAddActor (only bytes [9..13] = mov [rsp+8], rcx; NULL check done in hook)
    k = 0;
    memcpy(tramp_pa + k, exp_post_add + 9, 5);
    k += 5;
    tramp_pa[k++] = 0xFF; tramp_pa[k++] = 0x25;
    memset(tramp_pa + k, 0, 4); k += 4;
    *(void **)(tramp_pa + k) = (void *)((BYTE *)exe + HP_POST_ADD_ACTOR_RES); k += 8;

    DWORD old = 0;
    if (!VirtualProtect(tramp_ss, 64, PAGE_EXECUTE_READ, &old) ||
        !VirtualProtect(tramp_pa, 64, PAGE_EXECUTE_READ, &old)) {
        VirtualFree(tramp_ss, 0, MEM_RELEASE);
        VirtualFree(tramp_pa, 0, MEM_RELEASE);
        return;
    }

    g_hp_exe = (BYTE *)exe;
    g_hp_encrypt64 = (fn_hp_encrypt64)((BYTE *)exe + HP_FN_ENCRYPT64_RVA);
    g_hp_set_max = (fn_hp_set_max)((BYTE *)exe + HP_FN_SET_HP_MAX_RVA);
    g_orig_hp_set_status = (fn_hp_monster_set_status)tramp_ss;
    g_orig_hp_post_add = (fn_hp_post_add_actor)tramp_pa;

    if (VirtualProtect(site_ss, sizeof(exp_set_status), PAGE_EXECUTE_READWRITE, &old)) {
        site_ss[0] = 0x48; site_ss[1] = 0xB8;
        *(void **)(site_ss + 2) = (void *)hook_hp_monster_set_status;
        site_ss[10] = 0xFF; site_ss[11] = 0xE0;
        for (int i = 12; i < (int)sizeof(exp_set_status); i++) site_ss[i] = 0x90;
        VirtualProtect(site_ss, sizeof(exp_set_status), old, &old);
    }
    if (VirtualProtect(site_pa, sizeof(exp_post_add), PAGE_EXECUTE_READWRITE, &old)) {
        site_pa[0] = 0x48; site_pa[1] = 0xB8;
        *(void **)(site_pa + 2) = (void *)hook_hp_post_add_actor;
        site_pa[10] = 0xFF; site_pa[11] = 0xE0;
        site_pa[12] = 0x90; site_pa[13] = 0x90;
        VirtualProtect(site_pa, sizeof(exp_post_add), old, &old);
    }
    FlushInstructionCache(GetCurrentProcess(), tramp_ss, 64);
    FlushInstructionCache(GetCurrentProcess(), tramp_pa, 64);
    FlushInstructionCache(GetCurrentProcess(), site_ss, sizeof(exp_set_status));
    FlushInstructionCache(GetCurrentProcess(), site_pa, sizeof(exp_post_add));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "global-hp: hooked SetStatus=0x%X PostAddActor=0x%X\n",
                HP_MONSTER_SET_STATUS_RVA, HP_POST_ADD_ACTOR_RVA);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void patch_dynamic_apc_spawn(void)
{
    // SpawnAICharacter (0x143B62190) has a built-in dynamic, map-independent APC path
    // when SourceIndex == 0x2710 (10000, 0x143B621C3..0x143B62355) that creates the APC
    // directly from Template, honors Team/CanPass, enables AI, scales level, and picks a
    // walkable spawn point. Its only caller at RVA 0x3B6733A checks `cmp ebx, 0x2710; jl`
    // instead of `jle`, causing 10000 to fall through to `10000 % 10000 == 0`.
    static const BYTE expected[]    = { 0x81, 0xFB, 0x10, 0x27, 0x00, 0x00, 0x7C, 0x1B };
    static const BYTE replacement[] = { 0x81, 0xFB, 0x10, 0x27, 0x00, 0x00, 0x7E, 0x1B };
    patch_game_bytes(0x3B6733A, expected, replacement, 8);

    // The 0x2710 branch exits early at RVA 0x3B62347 (`mov dword ptr [r15+0x14], 5;
    // mov al, 1; jmp 0x143B62DF2`), skipping the shared post-spawn block at 0x143B62D9A
    // where vtable+0x590 calls CAICharacter::LoadAIScript (0x143CA8630). Route it into
    // 0x143B62D9A with r14 = rbx so .aic scripts, avatars, skills, and AI initialize.
    //   0x3B62347: 49 89 DE          mov r14, rbx
    //   0x3B6234A: E9 4B 0A 00 00    jmp 0x143B62D9A  (0x3B6234F + 0x0A4B == 0x3B62D9A)
    //   0x3B6234F: 90 x7             nop
    static const BYTE expected_init[] = {
        0x41, 0xC7, 0x47, 0x14, 0x05, 0x00, 0x00, 0x00,
        0xB0, 0x01, 0xE9, 0x9C, 0x0A, 0x00, 0x00
    };
    static const BYTE replacement_init[] = {
        0x49, 0x89, 0xDE, 0xE9, 0x4B, 0x0A, 0x00, 0x00,
        0x90, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90
    };
    patch_game_bytes(0x3B62347, expected_init, replacement_init, sizeof(expected_init));
}

// ---- 深渊柱子修复（US100 100级客户端） ----
// 1) SPO init case 5 (RVA 0x3B686FA / 0x3B6895E) 在调用 std::vector::erase (0x3B6E560)
//    后仍然执行 inc r14d / inc r9 / add r15, 0x60，导致单遍扫描时每 2 个连续同类型深渊波次
//    怪物/APC（如 30528 随机深渊）会漏掉第 2 个，既不刷出也不上报死亡，进而卡死深渊爆率结算。
//    通过 RWX stub 完成 erase 后恢复 rsi/r9 并直接跳回循环判断 (0x3B6898B)，保持当前下标。
// 2) 时空之门深渊柱子 16012 (TimeGateOfHellDungeonLeft) 的 OnHit (vtable+0x10D0，槽位 RVA
//    0x735EE70 -> 0x38A0050) 没有像 30528 那样在阶段未完成时补满 HP，高伤技能会在到达 Stage 6
//    前把柱子直接打死，导致无法触发 SpawnWave()，仅留下 Stage 1 的本地 64013 守卫 (EntityID=0xFFFF)。
//    在 Stage < 6 时若 HP <= 0 则补满 HP，并把当前阶段命中/伤害计数补到阈值以便正常推进阶段。
#define HELL_CASE5_ERASE1_RVA     0x3B686FA
#define HELL_CASE5_ERASE2_RVA     0x3B6895E
#define HELL_CASE5_ERASE_FN_RVA   0x3B6E560
#define HELL_CASE5_LOOP_CHK_RVA   0x3B6898B
#define HELL_16012_VTABLE_ONHIT   0x735EE70
#define HELL_16012_ONHIT_FN_RVA   0x38A0050

typedef void    (*fn_hell_16012_on_hit)(void *self, void *attacker, long long dmg, int a4, int a5, int a6);
typedef long long (*fn_hell_po_get_hp)(void *self);
typedef void    (*fn_hell_po_set_hp)(void *self, long long hp, int flag, BYTE sync);

static fn_hell_16012_on_hit g_orig_16012_on_hit = NULL;

static void hell_16012_refill_hp_if_dead(void *self, int advance_stage)
{
    if (self == NULL) {
        return;
    }
    BYTE *obj = (BYTE *)self;
    void **vt = *(void ***)self;
    if (vt == NULL) {
        return;
    }
    fn_hell_po_get_hp fn_get_cur = (fn_hell_po_get_hp)vt[0xAF0 / 8];
    fn_hell_po_get_hp fn_get_max = (fn_hell_po_get_hp)vt[0xAF8 / 8];
    fn_hell_po_set_hp fn_set_hp  = (fn_hell_po_set_hp)vt[0xAE8 / 8];
    if (fn_get_cur == NULL || fn_get_max == NULL || fn_set_hp == NULL) {
        return;
    }
    long long cur_hp = fn_get_cur(self);
    long long max_hp = fn_get_max(self);
    if (max_hp > 0 && cur_hp <= 0) {
        fn_set_hp(self, max_hp, 0, 1);
        if (advance_stage) {
            int hit_need = *(int *)(obj + 0x2A18);
            int dmg_need = *(int *)(obj + 0x2A1C);
            if (*(int *)(obj + 0x29A4) < hit_need) {
                *(int *)(obj + 0x29A4) = hit_need;
            }
            if (*(int *)(obj + 0x29A8) < dmg_need) {
                *(int *)(obj + 0x29A8) = dmg_need;
            }
        }
    }
}

static void hook_hell_16012_on_hit(void *self, void *attacker, long long dmg, int a4, int a5, int a6)
{
    fn_hell_16012_on_hit orig = g_orig_16012_on_hit;
    if (orig == NULL) {
        return;
    }
    if (self != NULL && *(int *)((BYTE *)self + 0x29AC) < 6) {
        hell_16012_refill_hp_if_dead(self, 1);
    }
    orig(self, attacker, dmg, a4, a5, a6);
    if (self != NULL && *(int *)((BYTE *)self + 0x29AC) < 6) {
        hell_16012_refill_hp_if_dead(self, 0);
    }
}

static void patch_hell_party_pillar_fixes(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    BYTE *base = (BYTE *)exe;
    int case5_ok = 0;
    int p16012_ok = 0;

    static const BYTE exp_erase_1[17] = {
        0x4C, 0x8D, 0x45, 0xD0, 0x48, 0x8D, 0x55, 0x08,
        0x49, 0x8D, 0x4D, 0x08, 0xE8, 0x55, 0x5E, 0x00, 0x00
    };
    static const BYTE exp_erase_2[17] = {
        0x4C, 0x8D, 0x45, 0xD0, 0x48, 0x8D, 0x55, 0x08,
        0x49, 0x8D, 0x4D, 0x08, 0xE8, 0xF1, 0x5B, 0x00, 0x00
    };
    if (is_rva_in_exe_image(exe, HELL_CASE5_ERASE1_RVA, sizeof(exp_erase_1)) &&
        is_rva_in_exe_image(exe, HELL_CASE5_ERASE2_RVA, sizeof(exp_erase_2)) &&
        is_rva_in_exe_image(exe, HELL_CASE5_ERASE_FN_RVA, 1) &&
        is_rva_in_exe_image(exe, HELL_CASE5_LOOP_CHK_RVA, 1) &&
        memcmp(base + HELL_CASE5_ERASE1_RVA, exp_erase_1, sizeof(exp_erase_1)) == 0 &&
        memcmp(base + HELL_CASE5_ERASE2_RVA, exp_erase_2, sizeof(exp_erase_2)) == 0) {
        BYTE *stub = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE);
        if (stub != NULL) {
            int p = 0;
            // lea r8, [rbp - 0x30]; lea rdx, [rbp + 0x08]; lea rcx, [r13 + 0x08]
            stub[p++] = 0x4C; stub[p++] = 0x8D; stub[p++] = 0x45; stub[p++] = 0xD0;
            stub[p++] = 0x48; stub[p++] = 0x8D; stub[p++] = 0x55; stub[p++] = 0x08;
            stub[p++] = 0x49; stub[p++] = 0x8D; stub[p++] = 0x4D; stub[p++] = 0x08;
            // mov rax, exe + 0x3B6E560; call rax
            stub[p++] = 0x48; stub[p++] = 0xB8;
            *(void **)(stub + p) = (void *)(base + HELL_CASE5_ERASE_FN_RVA);
            p += 8;
            stub[p++] = 0xFF; stub[p++] = 0xD0;
            // movabs rsi, 0x2aaaaaaaaaaaaaab
            stub[p++] = 0x48; stub[p++] = 0xBE;
            *(unsigned long long *)(stub + p) = 0x2AAAAAAAAAAAAAABULL;
            p += 8;
            // mov r9, [rbp - 0x78]
            stub[p++] = 0x4C; stub[p++] = 0x8B; stub[p++] = 0x4D; stub[p++] = 0x88;
            // mov rax, exe + 0x3B6898B; jmp rax
            stub[p++] = 0x48; stub[p++] = 0xB8;
            *(void **)(stub + p) = (void *)(base + HELL_CASE5_LOOP_CHK_RVA);
            p += 8;
            stub[p++] = 0xFF; stub[p++] = 0xE0;
            FlushInstructionCache(GetCurrentProcess(), stub, (SIZE_T)p);

            BYTE patch17[17];
            patch17[0] = 0x48;
            patch17[1] = 0xB8;
            *(void **)(patch17 + 2) = (void *)stub;
            patch17[10] = 0xFF;
            patch17[11] = 0xE0;
            memset(patch17 + 12, 0x90, 5);

            DWORD old1 = 0, old2 = 0;
            if (VirtualProtect(base + HELL_CASE5_ERASE1_RVA, 17, PAGE_EXECUTE_READWRITE, &old1)) {
                memcpy(base + HELL_CASE5_ERASE1_RVA, patch17, 17);
                VirtualProtect(base + HELL_CASE5_ERASE1_RVA, 17, old1, &old1);
                FlushInstructionCache(GetCurrentProcess(), base + HELL_CASE5_ERASE1_RVA, 17);
                case5_ok++;
            }
            if (VirtualProtect(base + HELL_CASE5_ERASE2_RVA, 17, PAGE_EXECUTE_READWRITE, &old2)) {
                memcpy(base + HELL_CASE5_ERASE2_RVA, patch17, 17);
                VirtualProtect(base + HELL_CASE5_ERASE2_RVA, 17, old2, &old2);
                FlushInstructionCache(GetCurrentProcess(), base + HELL_CASE5_ERASE2_RVA, 17);
                case5_ok++;
            }
        }
    }

    if (is_rva_in_exe_image(exe, HELL_16012_VTABLE_ONHIT, sizeof(void *))) {
        void **slot = (void **)(base + HELL_16012_VTABLE_ONHIT);
        void *expected = (void *)(base + HELL_16012_ONHIT_FN_RVA);
        if (*slot == expected) {
            DWORD old = 0;
            if (VirtualProtect(slot, sizeof(void *), PAGE_READWRITE, &old)) {
                g_orig_16012_on_hit = (fn_hell_16012_on_hit)expected;
                *slot = (void *)hook_hell_16012_on_hit;
                VirtualProtect(slot, sizeof(void *), old, &old);
                p16012_ok = 1;
            }
        }
    }

    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "hell-pillar: case5_erase_fix=%d/2 pillar_16012_onhit=%d\n", case5_ok, p16012_ok);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

static void *pf_trampoline(BYTE *p, int nbytes);
static int pf_patch_jmp(BYTE *p, void *hook, int nbytes);
static void install_ai_party_hooks(void);

static void install_pvp_random_match_hooks(void);

// Allow every profession/subclass (including 5th subclasses such as Ghostblade
// job=0 grow=5 and Enchantress job=11 grow=5) to enter Season 6 Ranked PvP
// (Type 8, 决斗场第6季 1) and Free PvP (Type 13, 自由决斗场 1) and queue matching.
// Verified in DFO_unpacked.exe:
//   RVA 0x16CF8C0: AllowRankedPvPJob(job, growType) — 5 callers (incl. 0x14107A493)
//   RVA 0x16CF9D0: AllowFreePvPJob(job, growType)   — 5 callers (incl. 0x14107A8E9)
static void patch_pvp_allow_all_jobs(void)
{
    static const BYTE ranked_expected[8] = { 0x48, 0x89, 0x6C, 0x24, 0x20, 0x57, 0x41, 0x56 };
    static const BYTE free_expected[8]   = { 0x48, 0x89, 0x5C, 0x24, 0x08, 0x48, 0x89, 0x6C };
    static const BYTE ret_true[8]        = { 0xB0, 0x01, 0xC3, 0x90, 0x90, 0x90, 0x90, 0x90 };
    // CanHiddenAPCMatch (0x142673F50) disables Hidden APC matching when RP >= 990 (0x3DE).
    // NOP the jge +7 at 0x142673FCF while keeping the NOTI 1218 enabled > 0 guard at 0x142673F54 intact.
    static const BYTE apc_rp_expected[8] = { 0x81, 0xFA, 0xDE, 0x03, 0x00, 0x00, 0x7D, 0x07 };
    static const BYTE apc_rp_patched[8]  = { 0x81, 0xFA, 0xDE, 0x03, 0x00, 0x00, 0x90, 0x90 };
    patch_game_bytes(0x16CF8C0, ranked_expected, ret_true, (int)sizeof(ret_true));
    patch_game_bytes(0x16CF9D0, free_expected,   ret_true, (int)sizeof(ret_true));
    patch_game_bytes(0x2673FC9, apc_rp_expected, apc_rp_patched, (int)sizeof(apc_rp_patched));
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "pvp-allow-jobs: applied ranked(0x16CF8C0), free(0x16CF9D0), and hidden-apc-rp-cap(0x2673FC9)\n");
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
    install_pvp_random_match_hooks();
}

// Keep the user's UI Size setting (option 0x57) active in Arena channels instead
// of forcing 100% (1067x600), and keep the Graphics Options UI Size slider (0x8F)
// enabled and writable in PvP channels.
// Verified in DFO_unpacked.exe (US v2.24.0.124):
//   RVA 0x378D83C: CConfig::GetU16(0x57) -> IsPvPChType() jne +0x11 -> NOP
//   RVA 0x245C666: Options UI open       -> IsPvPChType() jne +0xBA -> NOP
//   RVA 0x2467061: Options UI display    -> IsPvPChType() jne +0x13F -> NOP
//   RVA 0x245EB7A: Options UI save 0x57  -> IsPvPChType() jne +0xBA -> NOP
//                  (preserves `lea edi, [r14 - 1]` = 41 8D 7E FF for refcount!)
static void patch_pvp_ui_scale(void)
{
    static const BYTE get_u16_exp[9] = {
        0xE8, 0x6F, 0x7E, 0x2C, 0x00, 0x84, 0xC0, 0x75, 0x11
    };
    static const BYTE get_u16_pat[9] = {
        0xE8, 0x6F, 0x7E, 0x2C, 0x00, 0x84, 0xC0, 0x90, 0x90
    };
    static const BYTE opt_open_exp[13] = {
        0xE8, 0x45, 0x90, 0x5F, 0x01, 0x84, 0xC0, 0x0F, 0x85, 0xBA, 0x00, 0x00, 0x00
    };
    static const BYTE opt_open_pat[13] = {
        0xE8, 0x45, 0x90, 0x5F, 0x01, 0x84, 0xC0, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90
    };
    static const BYTE opt_disp_exp[13] = {
        0xE8, 0x4A, 0xE6, 0x5E, 0x01, 0x84, 0xC0, 0x0F, 0x85, 0x3F, 0x01, 0x00, 0x00
    };
    static const BYTE opt_disp_pat[13] = {
        0xE8, 0x4A, 0xE6, 0x5E, 0x01, 0x84, 0xC0, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90
    };
    static const BYTE opt_save_exp[17] = {
        0xE8, 0x31, 0x6B, 0x5F, 0x01, 0x41, 0x8D, 0x7E, 0xFF, 0x84, 0xC0, 0x0F, 0x85, 0xBA, 0x00, 0x00, 0x00
    };
    static const BYTE opt_save_pat[17] = {
        0xE8, 0x31, 0x6B, 0x5F, 0x01, 0x41, 0x8D, 0x7E, 0xFF, 0x84, 0xC0, 0x90, 0x90, 0x90, 0x90, 0x90, 0x90
    };

    patch_game_bytes(0x378D83C, get_u16_exp,  get_u16_pat,  (int)sizeof(get_u16_pat));
    patch_game_bytes(0x245C666, opt_open_exp, opt_open_pat, (int)sizeof(opt_open_pat));
    patch_game_bytes(0x2467061, opt_disp_exp, opt_disp_pat, (int)sizeof(opt_disp_pat));
    patch_game_bytes(0x245EB7A, opt_save_exp, opt_save_pat, (int)sizeof(opt_save_pat));

    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "pvp-ui-scale: patched GetConfigU16(0x57) and options UI slider checks\n");
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// Arena random matching hooks (fix unseeded CRT rand() and fixed per-match pool order).
// Verified in DFO.exe:
//   RVA 0x6076028: MSVC CRT srand(unsigned int seed)
//   RVA 0x26737E0: CNPVPArcadeSystem SwindlerLoader (shuffles Name List & Apc Pool)
//   RVA 0x26740E0: CNPVPArcadeSystem ArcadeShuffleFn (shuffles Arcade AI Ladder)
//   RVA 0x26752F0: CNPVPArcadeSystem TriggerHiddenAPC (pops lower_bound tier APC + Name List back)
#define PVP_CRT_SRAND_RVA          0x6076028
#define PVP_SWINDLER_LOAD_RVA      0x26737E0
#define PVP_ARCADE_SHUFFLE_RVA     0x26740E0
#define PVP_TRIGGER_HIDDEN_APC_RVA 0x26752F0

typedef void (__fastcall *fn_pvp_crt_srand)(unsigned int seed);
typedef ULONGLONG (__fastcall *fn_pvp_self_only)(void *self);
typedef void (__fastcall *fn_pvp_trigger_hidden_apc)(void *self);

static fn_pvp_crt_srand g_pvp_crt_srand = NULL;
static fn_pvp_self_only g_orig_pvp_swindler_load = NULL;
static fn_pvp_self_only g_orig_pvp_arcade_shuffle = NULL;
static fn_pvp_trigger_hidden_apc g_orig_pvp_trigger_hidden_apc = NULL;
static volatile LONG64 g_pvp_rng_seq = 0;
static INT32 g_pvp_recent_apcs[8] = {0};
static int g_pvp_recent_pos = 0;

static ULONGLONG pvp_rand_next_u64(void)
{
    LARGE_INTEGER qpc;
    qpc.QuadPart = 0;
    QueryPerformanceCounter(&qpc);
    ULONGLONG z = (ULONGLONG)qpc.QuadPart
                ^ (GetTickCount64() << 17)
                ^ ((ULONGLONG)GetCurrentProcessId() << 32)
                ^ ((ULONGLONG)GetCurrentThreadId() << 48)
                ^ ((ULONGLONG)InterlockedIncrement64(&g_pvp_rng_seq) * 0x9E3779B97F4A7C15ULL);
    z += 0x9E3779B97F4A7C15ULL;
    z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9ULL;
    z = (z ^ (z >> 27)) * 0x94D049BB133111EBULL;
    return z ^ (z >> 31);
}

static void pvp_seed_crt_rand(void)
{
    if (g_pvp_crt_srand != NULL) {
        ULONGLONG r = pvp_rand_next_u64();
        unsigned int seed = (unsigned int)(r ^ (r >> 32));
        if (seed == 0) {
            seed = 1;
        }
        __try {
            g_pvp_crt_srand(seed);
        } __except (EXCEPTION_EXECUTE_HANDLER) {
        }
    }
}

static const INT32 k_pvp_apc_easy[20] = {
    1296, 1297, 1298, 1299, 6296, 6297, 6298, 6299,
    11296, 11297, 11298, 11299, 21296, 21297, 21298, 21299,
    26296, 26297, 26298, 26299
};

static const INT32 k_pvp_apc_normal[51] = {
    1201, 1202, 1203, 1204, 56200, 56201, 56202, 56203,
    11201, 11202, 11203, 11204, 26201, 26202, 26203, 26204,
    21201, 21202, 21203, 21204, 71200, 71203, 71206, 71209,
    65121, 65122, 15121, 15122, 15123, 15124, 41201, 41202,
    41210, 41213, 41216, 6200, 6201, 6202, 6203,
    36200, 36201, 36202, 36203, 61200, 61203, 61206, 61209,
    31200, 31201, 31202, 31203
};

static const INT32 k_pvp_apc_expert[51] = {
    1205, 1206, 1207, 1208, 56204, 56205, 56206, 56207,
    11205, 11206, 11207, 11208, 26205, 26206, 26207, 26208,
    21205, 21206, 21207, 21208, 71201, 71204, 71207, 71210,
    65123, 65124, 15125, 15126, 15127, 15128, 41203, 41204,
    41211, 41214, 41217, 6204, 6205, 6206, 6207,
    36204, 36205, 36206, 36207, 61201, 61204, 61207, 61210,
    31204, 31205, 31206, 31207
};

static const INT32 k_pvp_apc_master[51] = {
    1209, 1210, 1211, 1212, 56208, 56209, 56210, 56211,
    11209, 11210, 11211, 11212, 26209, 26210, 26211, 26212,
    21209, 21210, 21211, 21212, 71202, 71205, 71208, 71211,
    65125, 65126, 15129, 15130, 15131, 15132, 41205, 41206,
    41212, 41215, 41218, 6208, 6209, 6210, 6211,
    36208, 36209, 36210, 36211, 61202, 61205, 61208, 61211,
    31208, 31209, 31210, 31211
};

static INT32 pvp_pick_random_apc_id(INT32 apc_rp)
{
    const INT32 *pool_a = NULL;
    size_t count_a = 0;
    const INT32 *pool_b = NULL;
    size_t count_b = 0;
    if (apc_rp <= 800) {
        pool_a = k_pvp_apc_easy;
        count_a = sizeof(k_pvp_apc_easy) / sizeof(k_pvp_apc_easy[0]);
        pool_b = k_pvp_apc_normal;
        count_b = sizeof(k_pvp_apc_normal) / sizeof(k_pvp_apc_normal[0]);
    } else if (apc_rp <= 1050) {
        pool_a = k_pvp_apc_normal;
        count_a = sizeof(k_pvp_apc_normal) / sizeof(k_pvp_apc_normal[0]);
        pool_b = k_pvp_apc_expert;
        count_b = sizeof(k_pvp_apc_expert) / sizeof(k_pvp_apc_expert[0]);
    } else {
        pool_a = k_pvp_apc_expert;
        count_a = sizeof(k_pvp_apc_expert) / sizeof(k_pvp_apc_expert[0]);
        pool_b = k_pvp_apc_master;
        count_b = sizeof(k_pvp_apc_master) / sizeof(k_pvp_apc_master[0]);
    }

    size_t total = count_a + count_b;
    INT32 chosen = pool_a[0];
    for (int attempt = 0; attempt < 12; attempt++) {
        size_t idx = (size_t)(pvp_rand_next_u64() % total);
        chosen = (idx < count_a) ? pool_a[idx] : pool_b[idx - count_a];
        int seen = 0;
        for (int i = 0; i < 8; i++) {
            if (g_pvp_recent_apcs[i] == chosen) {
                seen = 1;
                break;
            }
        }
        if (!seen) {
            break;
        }
    }
    g_pvp_recent_apcs[g_pvp_recent_pos & 7] = chosen;
    g_pvp_recent_pos++;
    return chosen;
}

static void pvp_swap_msvc_wstring(BYTE *a, BYTE *b)
{
    if (a == b) {
        return;
    }
    ULONGLONG cap_a = *(ULONGLONG *)(a + 0x20);
    ULONGLONG cap_b = *(ULONGLONG *)(b + 0x20);
    if (cap_a >= 8 || cap_b >= 8) {
        void *pa = *(void **)a;
        void *pb = *(void **)b;
        *(void **)a = pb;
        *(void **)b = pa;
        if (pb != NULL) {
            *(void **)pb = (void *)a;
        }
        if (pa != NULL) {
            *(void **)pa = (void *)b;
        }
    }
    BYTE tmp[32];
    memcpy(tmp, a + 0x08, sizeof(tmp));
    memcpy(a + 0x08, b + 0x08, sizeof(tmp));
    memcpy(b + 0x08, tmp, sizeof(tmp));
}

static ULONGLONG __fastcall hook_pvp_swindler_load(void *self)
{
    pvp_seed_crt_rand();
    return g_orig_pvp_swindler_load(self);
}

static ULONGLONG __fastcall hook_pvp_arcade_shuffle(void *self)
{
    pvp_seed_crt_rand();
    return g_orig_pvp_arcade_shuffle(self);
}

static void __fastcall hook_pvp_trigger_hidden_apc(void *self)
{
    pvp_seed_crt_rand();
    if (self != NULL) {
        BYTE *name_begin = *(BYTE **)((BYTE *)self + 0x150);
        BYTE *name_end   = *(BYTE **)((BYTE *)self + 0x158);
        SIZE_T name_count = 0;
        if (name_begin != NULL && name_end > name_begin) {
            SIZE_T bytes = (SIZE_T)(name_end - name_begin);
            if ((bytes % 0x28) == 0) {
                name_count = bytes / 0x28;
                if (name_count >= 2) {
                    SIZE_T pick = (SIZE_T)(pvp_rand_next_u64() % name_count);
                    pvp_swap_msvc_wstring(name_begin + pick * 0x28, name_begin + (name_count - 1) * 0x28);
                }
            }
        }
        INT32 prev_apc = *(INT32 *)((BYTE *)self + 0x10);
        *(INT32 *)((BYTE *)self + 0x10) = 0;
        g_orig_pvp_trigger_hidden_apc(self);
        INT32 orig_apc = *(INT32 *)((BYTE *)self + 0x10);
        if (orig_apc > 0) {
            INT32 apc_rp = *(INT32 *)((BYTE *)self + 0x08);
            INT32 chosen_apc = pvp_pick_random_apc_id(apc_rp);
            *(INT32 *)((BYTE *)self + 0x10) = chosen_apc;
            if (g_log != NULL) {
                EnterCriticalSection(&g_cs);
                fprintf(g_log, "pvp-random-match: hidden-apc rp=%d orig=%d chosen=%d name_pool=%Iu\n",
                        (int)apc_rp, (int)orig_apc, (int)chosen_apc, name_count);
                fflush(g_log);
                LeaveCriticalSection(&g_cs);
            }
        } else {
            *(INT32 *)((BYTE *)self + 0x10) = prev_apc;
        }
    } else {
        g_orig_pvp_trigger_hidden_apc(self);
    }
}

static void install_pvp_random_match_hooks(void)
{
    static int installed = 0;
    if (installed) {
        return;
    }
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    BYTE *base = (BYTE *)exe;
    static const BYTE exp_srand[8] = {
        0x40, 0x53, 0x48, 0x83, 0xEC, 0x20, 0x8B, 0xD9
    };
    static const BYTE exp_swindler_load[16] = {
        0x48, 0x8B, 0xC4, 0x55, 0x41, 0x54, 0x41, 0x55,
        0x41, 0x56, 0x41, 0x57, 0x48, 0x8D, 0x68, 0xC8
    };
    static const BYTE exp_arcade_shuffle[16] = {
        0x48, 0x8B, 0xC4, 0x55, 0x41, 0x54, 0x41, 0x55,
        0x41, 0x56, 0x41, 0x57, 0x48, 0x8D, 0x68, 0xA1
    };
    static const BYTE exp_trigger_hidden[15] = {
        0x48, 0x89, 0x5C, 0x24, 0x18, 0x55, 0x56, 0x57,
        0x48, 0x83, 0xEC, 0x40, 0x48, 0x8B, 0xF1
    };

    int srand_ok = 0;
    int load_ok = 0;
    int arcade_ok = 0;
    int trigger_ok = 0;

    if (is_rva_in_exe_image(exe, PVP_CRT_SRAND_RVA, sizeof(exp_srand)) &&
        memcmp(base + PVP_CRT_SRAND_RVA, exp_srand, sizeof(exp_srand)) == 0) {
        // Store srand pointer only; do NOT call into DFO.exe CRT during DllMain
        // because Themida has not resolved DFO.exe's IAT yet.
        g_pvp_crt_srand = (fn_pvp_crt_srand)(base + PVP_CRT_SRAND_RVA);
        srand_ok = 1;
    }

    if (is_rva_in_exe_image(exe, PVP_SWINDLER_LOAD_RVA, sizeof(exp_swindler_load)) &&
        memcmp(base + PVP_SWINDLER_LOAD_RVA, exp_swindler_load, sizeof(exp_swindler_load)) == 0) {
        g_orig_pvp_swindler_load = (fn_pvp_self_only)pf_trampoline(base + PVP_SWINDLER_LOAD_RVA, (int)sizeof(exp_swindler_load));
        if (g_orig_pvp_swindler_load != NULL &&
            pf_patch_jmp(base + PVP_SWINDLER_LOAD_RVA, (void *)hook_pvp_swindler_load, (int)sizeof(exp_swindler_load))) {
            load_ok = 1;
        }
    }

    if (is_rva_in_exe_image(exe, PVP_ARCADE_SHUFFLE_RVA, sizeof(exp_arcade_shuffle)) &&
        memcmp(base + PVP_ARCADE_SHUFFLE_RVA, exp_arcade_shuffle, sizeof(exp_arcade_shuffle)) == 0) {
        g_orig_pvp_arcade_shuffle = (fn_pvp_self_only)pf_trampoline(base + PVP_ARCADE_SHUFFLE_RVA, (int)sizeof(exp_arcade_shuffle));
        if (g_orig_pvp_arcade_shuffle != NULL &&
            pf_patch_jmp(base + PVP_ARCADE_SHUFFLE_RVA, (void *)hook_pvp_arcade_shuffle, (int)sizeof(exp_arcade_shuffle))) {
            arcade_ok = 1;
        }
    }

    if (is_rva_in_exe_image(exe, PVP_TRIGGER_HIDDEN_APC_RVA, sizeof(exp_trigger_hidden)) &&
        memcmp(base + PVP_TRIGGER_HIDDEN_APC_RVA, exp_trigger_hidden, sizeof(exp_trigger_hidden)) == 0) {
        g_orig_pvp_trigger_hidden_apc = (fn_pvp_trigger_hidden_apc)pf_trampoline(base + PVP_TRIGGER_HIDDEN_APC_RVA, (int)sizeof(exp_trigger_hidden));
        if (g_orig_pvp_trigger_hidden_apc != NULL &&
            pf_patch_jmp(base + PVP_TRIGGER_HIDDEN_APC_RVA, (void *)hook_pvp_trigger_hidden_apc, (int)sizeof(exp_trigger_hidden))) {
            trigger_ok = 1;
        }
    }

    installed = 1;
    if (g_log != NULL) {
        EnterCriticalSection(&g_cs);
        fprintf(g_log, "pvp-random-match: installed srand=%d swindler_load=%d arcade_shuffle=%d trigger_hidden=%d\n",
                srand_ok, load_ok, arcade_ok, trigger_ok);
        fflush(g_log);
        LeaveCriticalSection(&g_cs);
    }
}

// Guard NULL pointer dereference inside CommunityWindowVer2 Combobox_Group
// lookup (0x14227C6FA -> 0x1400FB6F0 -> 0x1400FB763) when opening
// UI/Community/friends_requestlist_request.xui before group strings are initialized.
static void patch_community_group_null_guard(void)
{
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    static const DWORD site_rva = 0x227C6FA;
    static const BYTE site_expected[19] = {
        0x48, 0x8B, 0xD5,                         // mov rdx, rbp
        0x48, 0x8B, 0xCE,                         // mov rcx, rsi
        0xE8, 0xEB, 0xEF, 0xE7, 0xFD,             // call 0x1400FB6F0
        0xC7, 0x44, 0x24, 0x20, 0x01, 0x00, 0x00, 0x00 // mov dword ptr [rsp+0x20], 1
    };
    if (!is_rva_in_exe_image(exe, site_rva, sizeof(site_expected)) ||
        !is_rva_in_exe_image(exe, 0xFB6F0, 4) ||
        !is_rva_in_exe_image(exe, 0x227C70D, 4)) {
        return;
    }
    BYTE *site = (BYTE *)exe + site_rva;
    if (memcmp(site, site_expected, sizeof(site_expected)) != 0) {
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "community-group-null-guard: pattern mismatch at 0x%lX\n", (unsigned long)site_rva);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        return;
    }
    BYTE *stub = (BYTE *)VirtualAlloc(NULL, 128, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (stub == NULL) {
        return;
    }
    memset(stub, 0, 128);
    // Static empty UTF-16LE string at stub + 96 (4 zero bytes).
    BYTE *empty_wstr = stub + 96;
    int k = 0;
    stub[k++] = 0x48; stub[k++] = 0x85; stub[k++] = 0xED; // test rbp, rbp
    stub[k++] = 0x75; stub[k++] = 0x07;                   // jne +7
    stub[k++] = 0x48; stub[k++] = 0x8D; stub[k++] = 0x2D; // lea rbp, [rip + rel32]
    LONG rel = (LONG)(empty_wstr - (stub + k + 4));
    memcpy(stub + k, &rel, 4); k += 4;
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0xD5; // mov rdx, rbp
    stub[k++] = 0x48; stub[k++] = 0x8B; stub[k++] = 0xCE; // mov rcx, rsi
    stub[k++] = 0x48; stub[k++] = 0xB8;                   // mov rax, std::wstring ctor
    void *ctor = (void *)((BYTE *)exe + 0xFB6F0);
    memcpy(stub + k, &ctor, 8); k += 8;
    stub[k++] = 0xFF; stub[k++] = 0xD0;                   // call rax
    // mov dword ptr [rsp+0x20], 1
    static const BYTE set_flag[8] = { 0xC7, 0x44, 0x24, 0x20, 0x01, 0x00, 0x00, 0x00 };
    memcpy(stub + k, set_flag, sizeof(set_flag)); k += (int)sizeof(set_flag);
    stub[k++] = 0xFF; stub[k++] = 0x25;                   // jmp qword ptr [rip + 0]
    memset(stub + k, 0, 4); k += 4;
    void *ret_addr = (void *)((BYTE *)exe + 0x227C70D);
    memcpy(stub + k, &ret_addr, 8); k += 8;

    DWORD old = 0;
    if (VirtualProtect(stub, 128, PAGE_EXECUTE_READ, &old) &&
        VirtualProtect(site, sizeof(site_expected), PAGE_EXECUTE_READWRITE, &old)) {
        site[0] = 0x49; site[1] = 0xBB; // mov r11, stub
        memcpy(site + 2, &stub, 8);
        site[10] = 0x41; site[11] = 0xFF; site[12] = 0xE3; // jmp r11
        for (size_t i = 13; i < sizeof(site_expected); i++) {
            site[i] = 0x90;
        }
        VirtualProtect(site, sizeof(site_expected), old, &old);
        FlushInstructionCache(GetCurrentProcess(), stub, 128);
        FlushInstructionCache(GetCurrentProcess(), site, sizeof(site_expected));
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "community-group-null-guard: patched 0x227C6FA -> %p\n", (void *)stub);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
    } else {
        VirtualFree(stub, 0, MEM_RELEASE);
    }
}

static void patch_game_startup_checks(int fast_channel_select, int skip_server_select, int ime_fix)
{
    // US100 NGS 初始化成功判定：0x4EC40B7 的 je 0x4EC40E1 -> jmp，
    // 强制 init-OK 包装函数返回成功（等价于跳过 NGS 失败退出路径）。
    static const BYTE ngs_expected[] = { 0x74, 0x28 };
    static const BYTE ngs_replacement[] = { 0xEB, 0x28 };
    patch_game_bytes(0x4EC40B7, ngs_expected, ngs_replacement, 2);

    patch_ev500_soul_anvil_ui();
    patch_expert_produce_gauge_align();
    patch_ev802_blitz_pass_select();
    patch_level_gap_chat_dedup();
    patch_equip_sell_price_fallback();
    patch_weapon_auto_unequip_guard();
    patch_partset_null_guard();
    patch_community_group_null_guard();
    patch_crash_diagnostics();
    patch_channel_utf8_mb2wc();
    patch_global_hp_hooks();
    patch_dynamic_apc_spawn();
    patch_hell_party_pillar_fixes();
    patch_pvp_allow_all_jobs();
    patch_pvp_ui_scale();
    install_ai_party_hooks();

    if (ime_fix) {
        // 美服客户端在 WM_SETFOCUS (0x38B775D) 与 WM_KEYDOWN (0x4FCB15C) 中直接调用
        // DefWindowProcW(hwnd, WM_IME_SETCONTEXT, 0, ISC_SHOWUIALL)，每次聚焦和按键都会
        // 强行注销 IME 上下文。NOP 掉这两处调用，由 hook_game_wndproc 正常转发 IME 消息。
        static const BYTE focus_ime_expected[] = { 0xFF, 0x15, 0xCD, 0x94, 0xBE, 0x02 };
        static const BYTE key_ime_expected[]   = { 0xFF, 0x15, 0xCE, 0x5A, 0x4D, 0x01 };
        static const BYTE nop6[]               = { 0x90, 0x90, 0x90, 0x90, 0x90, 0x90 };
        patch_game_bytes(0x38B775D, focus_ime_expected, nop6, 6);
        patch_game_bytes(0x4FCB15C, key_ime_expected, nop6, 6);
        patch_ime_focus_hooks();
    }

    patch_return_to_town_hooks();

    if (fast_channel_select) {
        // 1) CNSelectChannelModule::AutoSelectChannel (0x3701fe0):
        //    仅在未连接状态（冷启动）下将 tryCount_ 直接置为 6 以跳过 18s 黑屏等待；
        //    在游戏内切换频道（已连接目标频道等待 NOTI 1 -> CMD 1554 -> ACK 1）时保持原值，
        //    防止误触发 CMD 3 退出 + Disconnect() 中断换频。
        patch_fast_channel_select_hook();

        // 2) CSelectServerWindow::onConnect (0x4AC9460):
        //    0x4AC94BE: je 0x4AC94CF -> jmp 0x4AC94CF
        //    点击「Select Server -> Connect」时原逻辑会因 0x1400fd0f0 恒为真而跳回
        //    0x3703f40 -> AutoSelectChannel 触发二次黑屏；改为直达 OpenWindow(0xD7) 频道选择界面。
        static const BYTE srv_expected[]    = { 0x74, 0x0F };
        static const BYTE srv_replacement[] = { 0xEB, 0x0F };
        patch_game_bytes(0x4AC94BE, srv_expected, srv_replacement, 2);

        if (skip_server_select) {
            // 3) CNSelectChannelModule::AutoSelectChannel (0x3702192 / 0x3702258):
            //    mov edx, 0x364 (SelectServer) -> mov edx, 0xD7 (SelectChannelWindow2017)
            //    当本地已记录服务器（非 0x13 未选态）时，首帧已通过 0x3419f10 + 0x447ff270
            //    注册好 0xD7，直接打开频道选择界面；首次启动未选服仍由 0x3702bd4 自动走 0x364。
            static const BYTE win_expected[]    = { 0xBA, 0x64, 0x03, 0x00, 0x00 };
            static const BYTE win_replacement[] = { 0xBA, 0xD7, 0x00, 0x00, 0x00 };
            patch_game_bytes(0x3702192, win_expected, win_replacement, 5);
            patch_game_bytes(0x3702258, win_expected, win_replacement, 5);
        }
    }
}

// ---- 面板供数（115US 形式）：在索引 getter 边界覆写返回值 ----
// 实测依据（2026-09-22，活体捕获 + 截图）：
//   * 面板显示值（HP/MP/四维/攻防/暴击/速度…）来自三个带索引的 stat getter：
//       0x3ED8E50 (rcx=src, edx=idx)          -> eax   int
//       0x3EDF9E0 (rcx, edx, r8d, r9d, 栈×2)  -> xmm0  float
//       0x3EDAFC0 (rcx, edx, r8)              -> xmm0  float
//     它们读 stat 源对象 +0x1330/+0x1428 的索引映射表（链表节点 key@+0x1C）。
//   * 安全槽数组 +0x30C+8k 的直写实验（首轮 panelfill）对显示无效：显示不读它。
//   * 强制补跑结算 settle(actor,1) 安全但不触发面板写方（vtable[45]）。
//   所以 115 式"服务端值直达面板"的正确注入点就是 getter 边界：钩住三个 getter，
//   对 idx 0..28 返回标记值（2000+idx），面板即读数——哪个字段显示哪个标记，
//   一次截图得到完整"索引→字段"映射；随后把标记换成服务端真值即点亮面板。
// 三个函数的序言都是完整指令边界（12/14/15 字节），trampoline 安全。
// 开关：ngs_stub.ini 里 panelfill=1（默认 0，对正常启动零影响）。
#define PF_INT_GETTER_RVA  0x3ED8E50
#define PF_F3_GETTER_RVA   0x3EDF9E0
#define PF_F2_GETTER_RVA   0x3EDAFC0
#define PF_IDX_MAX         127

static volatile LONG g_pf_on = 0;
static BYTE *g_pf_exe2 = NULL;

typedef int   (*pf_int_fn)(void *src, int idx);
typedef float (*pf_f3_fn)(void *src, int idx, unsigned a, unsigned b, float c, int d);
typedef float (*pf_f2_fn)(void *src, int idx, void *r8);
static pf_int_fn g_pf_orig_int = NULL;
static pf_f3_fn g_pf_orig_f3 = NULL;
static pf_f2_fn g_pf_orig_f2 = NULL;
static int g_pf_log_budget = 40;

static void pf_log_hit(const char *which, int idx, void *ret)
{
    if (g_pf_log_budget <= 0 || g_log == NULL) {
        return;
    }
    g_pf_log_budget--;
    fprintf(g_log, "panelfill: %s idx=%d caller=%p\n", which, idx, ret);
    fflush(g_log);
}

static int __fastcall hook_pf_int(void *src, int idx)
{
    int plugin_val = 0;
    if (plugin_host_dispatch_stat_int(src, idx, &plugin_val)) {
        return plugin_val;
    }
    if (g_pf_on) {
        pf_log_hit("int", idx, _ReturnAddress());
        return 2000 + idx;
    }
    return g_pf_orig_int(src, idx);
}

static float __fastcall hook_pf_f3(void *src, int idx, unsigned a, unsigned b, float c, int d)
{
    float plugin_val = 0.0f;
    if (plugin_host_dispatch_stat_f3(src, idx, a, b, c, d, &plugin_val)) {
        return plugin_val;
    }
    if (g_pf_on) {
        pf_log_hit("f3", idx, _ReturnAddress());
        return (float)(2000 + idx);
    }
    return g_pf_orig_f3(src, idx, a, b, c, d);
}

static float __fastcall hook_pf_f2(void *src, int idx, void *r8)
{
    float plugin_val = 0.0f;
    if (plugin_host_dispatch_stat_f2(src, idx, r8, &plugin_val)) {
        return plugin_val;
    }
    if (g_pf_on) {
        pf_log_hit("f2", idx, _ReturnAddress());
        return (float)(2000 + idx);
    }
    return g_pf_orig_f2(src, idx, r8);
}

// 复制 nbytes 序言到可执行 trampoline，尾部跳回原函数 +nbytes。
static void *pf_trampoline(BYTE *p, int nbytes)
{
    BYTE *t = (BYTE *)VirtualAlloc(NULL, 64, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    DWORD old = 0;
    if (t == NULL) {
        return NULL;
    }
    memcpy(t, p, nbytes);
    t[nbytes] = 0xFF;
    t[nbytes + 1] = 0x25;
    memset(t + nbytes + 2, 0, 4);
    *(void **)(t + nbytes + 6) = p + nbytes;
    if (!VirtualProtect(t, 64, PAGE_EXECUTE_READ, &old)) {
        VirtualFree(t, 0, MEM_RELEASE);
        return NULL;
    }
    FlushInstructionCache(GetCurrentProcess(), t, 64);
    return t;
}

// 12 字节 RIP 间接跳转补丁：48 B8 <imm64> FF E0，其余填 nop。
static int pf_patch_jmp(BYTE *p, void *hook, int nbytes)
{
    DWORD old = 0;
    int i;
    if (!VirtualProtect(p, nbytes, PAGE_EXECUTE_READWRITE, &old)) {
        return 0;
    }
    p[0] = 0x48;
    p[1] = 0xB8;
    *(void **)(p + 2) = hook;
    p[10] = 0xFF;
    p[11] = 0xE0;
    for (i = 12; i < nbytes; i++) {
        p[i] = 0x90;
    }
    VirtualProtect(p, nbytes, old, &old);
    FlushInstructionCache(GetCurrentProcess(), p, nbytes);
    return 1;
}

static volatile LONG g_pf_installed = 0;

static int ensure_panel_getters_installed(void)
{
    if (InterlockedCompareExchange(&g_pf_installed, 1, 0) != 0) {
        return g_pf_orig_int != NULL && g_pf_orig_f3 != NULL && g_pf_orig_f2 != NULL;
    }
    HMODULE exe = GetModuleHandleA(NULL);
    BYTE *pi, *p3, *p2;
    static const BYTE exp_int[] = {0x48,0x8B,0xC4,0x55,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57};
    static const BYTE exp_f3[]  = {0x44,0x89,0x44,0x24,0x18,0x55,0x53,0x56,0x41,0x54,0x41,0x56,0x41,0x57};
    static const BYTE exp_f2[]  = {0x48,0x89,0x5C,0x24,0x08,0x48,0x89,0x74,0x24,0x10,0x57,0x48,0x83,0xEC,0x50};
    if (exe == NULL ||
        !is_rva_in_exe_image(exe, PF_INT_GETTER_RVA, sizeof(exp_int)) ||
        !is_rva_in_exe_image(exe, PF_F3_GETTER_RVA, sizeof(exp_f3)) ||
        !is_rva_in_exe_image(exe, PF_F2_GETTER_RVA, sizeof(exp_f2))) {
        return 0;
    }
    g_pf_exe2 = (BYTE *)exe;
    pi = (BYTE *)exe + PF_INT_GETTER_RVA;
    p3 = (BYTE *)exe + PF_F3_GETTER_RVA;
    p2 = (BYTE *)exe + PF_F2_GETTER_RVA;
    if (memcmp(pi, exp_int, sizeof(exp_int)) != 0 ||
        memcmp(p3, exp_f3, sizeof(exp_f3)) != 0 ||
        memcmp(p2, exp_f2, sizeof(exp_f2)) != 0) {
        fprintf(g_log, "panelfill: getter prologue mismatch, not installed\n");
        return 0;
    }
    g_pf_orig_int = (pf_int_fn)pf_trampoline(pi, (int)sizeof(exp_int));
    g_pf_orig_f3 = (pf_f3_fn)pf_trampoline(p3, (int)sizeof(exp_f3));
    g_pf_orig_f2 = (pf_f2_fn)pf_trampoline(p2, (int)sizeof(exp_f2));
    if (g_pf_orig_int == NULL || g_pf_orig_f3 == NULL || g_pf_orig_f2 == NULL) {
        fprintf(g_log, "panelfill: trampoline alloc failed\n");
        return 0;
    }
    if (!pf_patch_jmp(pi, (void *)hook_pf_int, (int)sizeof(exp_int)) ||
        !pf_patch_jmp(p3, (void *)hook_pf_f3, (int)sizeof(exp_f3)) ||
        !pf_patch_jmp(p2, (void *)hook_pf_f2, (int)sizeof(exp_f2))) {
        fprintf(g_log, "panelfill: jmp patch failed\n");
        return 0;
    }
    return 1;
}

static void install_panel_fill(void)
{
    if (!ensure_panel_getters_installed()) {
        return;
    }
    InterlockedExchange(&g_pf_on, 1);
    fprintf(g_log, "panelfill: getter overrides installed (idx 0..%d -> 2000+idx)\n", PF_IDX_MAX);
}

// ---- Player-Identity Party AI (CUserCharac) ----
// Keeps AI party teammates as real CUserCharac players inside g_pParty (no APC / CAICharacter
// spawns, no Squad HUD shim, no solo NOTI 9 shrink). Installs 7 minimal, byte-verified hooks:
//   1. CUserCharac::IsMyControl (0x3D10880): direct 14-byte jump (RIP-relative call at +9).
//   2. Playable IsMyControl     (0x3CA1900): trampoline hook; all 17 playable job vtables
//      override vtbl[0x540] with 0x3CA1900 (sub-entities delegate here too).
//   3. CObject::IsMyControl     (0x3BC19D0): direct 14-byte jump (RIP-relative call at +9)
//      so monsters assigned to AI party slots 1..3 run locally instead of freezing.
//   4. CStage::AddPartyUsers    (0x3EA8D20): attaches native virtual CInput + InitInputBindings,
//      discovers & scales all profession skills, rebuilds stats, fills HP/MP, syncs combat phases
//      and CParty scene/map table.
//   5. CUserCharac::Proc        (0x3D2CE70): per-frame AI movement via native virtual key provider
//      + CInput::Update, skill queue, basic X attack, and zero-wait room-exit gate follow.
//   6. NOTI 9 handler           (0x3500D60): cleanly detaches virtual key provider when leaving
//      party or returning to Town (keeping private CInput allocation owned by CUserCharac to
//      avoid double-free in ~CUserCharac).
//   7. CParty::IsAllSynced      (0x3F19470): syncs CParty scene/map table to local slot and
//      returns 1 immediately so dungeon loading & room transitions never wait on AI peers.

#define UAP_MAX_SLOTS              3
#define UAP_MAX_SKILLS             512
#define UAP_MAX_VKEYS              16

// Verified virtual key codes from CUserCharac::InitInputBindings (0x143D07B8F..0x143D07C63
// and 0x143D08071..0x143D081C1).
#define UAP_VKEY_LEFT              0
#define UAP_VKEY_RIGHT             1
#define UAP_VKEY_UP                2
#define UAP_VKEY_DOWN              3
#define UAP_VKEY_ATTACK            0x4E
#define UAP_VKEY_JUMP              0x39
#define UAP_VKEY_SKILL             0x4C

#define UAP_SKILL_QUICK_REBOUND    46
#define UAP_SKILL_BACKSTEP         169
#define UAP_SKILL_ANCIENT_MEMORY   176
#define UAP_SKILL_INDOMITABLE      180

#define UAP_MAX_BUFFS              8
#define UAP_BUFF_FLAG_SELF         0x01
#define UAP_BUFF_FLAG_PARTY        0x02
#define UAP_BUFF_FLAG_HEAL         0x04
#define UAP_BUFF_FLAG_ALLY_TARGET  0x08

#define UAP_STATE_STAND            0
#define UAP_STATE_DAMAGE           3
#define UAP_STATE_DOWN             4
#define UAP_STATE_DIE              5
#define UAP_STATE_ATTACK           8
#define UAP_STATE_MOVE             14
#define UAP_STATE_BASIC_ATK        15

#define UAP_GLOBAL_PARTY_RVA       0x9788DA0
#define UAP_GLOBAL_LOCAL_PARTY_RVA 0x9788D80

#define UAP_FN_IS_MY_CONTROL_RVA   0x3D10880
#define UAP_FN_PLR_IS_MY_CTRL_RVA  0x3CA1900
#define UAP_FN_IS_MY_CTRL_HLP_RVA  0x2864C00
#define UAP_FN_OBJ_IS_MY_CTRL_RVA  0x3BC19D0
#define UAP_FN_OBJ_ALWAYS_LOC_RVA  0x3BC07D0
#define UAP_FN_OBJ_GET_CTRL_SL_RVA 0x3BBDD70
#define UAP_FN_GM_GET_MY_SLOT_RVA  0x3A53FF0
#define UAP_FN_ADD_PARTY_USERS_RVA 0x3EA8D20
#define UAP_FN_CHARAC_PROC_RVA     0x3D2CE70
#define UAP_FN_NOTI9_HANDLER_RVA   0x3500D60
#define UAP_FN_CINEMATIC_UPD_RVA   0x1F9B800
#define UAP_FN_CINEMATIC_SYNC_RVA  0x1F98C20
#define UAP_FN_SET_CAST_SUBSTATE_RVA 0x3CCD380
#define UAP_FN_UDP_SEND_DISPATCH_RVA 0x47D5700

#define UAP_FN_GET_GAME_MGR_RVA    0x347CF60
#define UAP_FN_GET_SCENE_TYPE_RVA  0x3A538F0
#define UAP_FN_GET_LOCAL_PLR_RVA   0x3EFE5C0
#define UAP_FN_PARTY_GET_MEM_RVA   0x3F18070
#define UAP_FN_PARTY_MY_SLOT_RVA   0x3F17790
#define UAP_FN_PARTY_IS_SYNCED_RVA 0x3F19470
#define UAP_FN_LOCAL_GET_MEM_RVA   0x3F11700
#define UAP_FN_PM_GET_CHARAC_RVA   0x3F04EB0
#define UAP_FN_GAME_ALLOC_RVA      0x4F15B30
#define UAP_FN_GAME_FREE_RVA       0x4F29890
#define UAP_FN_VEC_INT_INIT_RVA    0x0102220
#define UAP_FN_VEC_INT_EMPLACE_RVA 0x00FEC70
#define UAP_FN_VEC_INT_CLEAR_RVA   0x0109D10
#define UAP_FN_DECRYPT_INT_RVA     0x4F1F2A0
#define UAP_FN_DECRYPT_MEM_RVA     0x5AB2640
#define UAP_FN_OBJ_SET_PHASES_RVA  0x3D9B270

#define UAP_FN_CINPUT_CTOR_RVA     0x4E7B5F0
#define UAP_FN_CINPUT_SET_VIRT_RVA 0x047AF00
#define UAP_FN_INIT_INP_BIND_RVA   0x3D07B50

#define UAP_FN_SKILL_GET_MAX_RVA   0x3EDE1B0
#define UAP_FN_SKILL_LEARN_LV_RVA  0x3EDE000
#define UAP_FN_SKILL_IS_AWAK_RVA   0x3EE83C0
#define UAP_FN_SKILL_GET_LV_RVA    0x3EDA290
#define UAP_FN_SKILL_SET_LV_RVA    0x3EF0C00
#define UAP_FN_SM_GET_SKILL_RVA    0x3EF8C80
#define UAP_FN_SM_GET_EFF_SK_RVA   0x3EF8B80
#define UAP_FN_SKILL_ENC_ID_RVA    0x3EE2860
#define UAP_FN_SKILL_IS_USABLE_RVA 0x3EE8790
#define UAP_FN_SKILL_IS_ACTIVE_RVA 0x3EE69C0
#define UAP_FN_SKILL_SET_1B88_RVA  0x3EEFE10
#define UAP_FN_SKILL_IS_ON_CD_RVA  0x3ED9AB0
#define UAP_FN_SKILL_IS_COOLTIME_RVA 0x3EE7C30
#define UAP_FN_SM_CTOR_RVA         0x3EF5F90
#define UAP_FN_GET_SM_RVA          0x3D03E70
#define UAP_FN_USE_SKILL_RVA       0x3D69690
#define UAP_FN_SM_USE_SKILL_RVA    0x3EF96C0
#define UAP_FN_SM_QUEUE_SKILL_RVA  0x3EFCCD0

#define UAP_FN_GET_OBJ_MGR_RVA     0x352BBE0
#define UAP_FN_GET_ROOM_OBJS_RVA   0x352BE50
#define UAP_FN_OBJ_LIST_COUNT_RVA  0x3E012D0
#define UAP_FN_OBJ_LIST_AT_RVA     0x3E011D0
#define UAP_FN_OBJ_IS_ENEMY_RVA    0x3D8CB30
#define UAP_FN_OBJ_GET_POS_X_RVA   0x3BBFDF0
#define UAP_FN_OBJ_GET_POS_Y_RVA   0x3BBFEB0

#define UAP_FN_MAP_HAS_DOOR_RVA    0x2F8F7A0
#define UAP_FN_MAP_DOOR_RECT_RVA   0x2F8D5F0
#define UAP_FN_OBJ_IN_RECT_RVA     0x2F8E6A0

#define UAP_FN_ANIM_CUR_FRAME_RVA  0x4C261D0
#define UAP_FN_ANIM_IS_END_RVA     0x4C26660
#define UAP_FN_ANIM_GET_SPEED_RVA  0x4C42940
#define UAP_FN_ANIM_SET_SPEED_RVA  0x4C53DA0
#define UAP_FN_ANIM_SET_PAUSE_RVA  0x4C50350
#define UAP_FN_ANIM_SET_FLAG6_RVA  0x4C502A0
#define UAP_PATCH_SKILL_END_RVA    0x3D2F8CB

#define UAP_COMBAT_SKILL_WINDOW    0
#define UAP_COMBAT_ATK_WEAVE       1

typedef void *(__fastcall *uap_get_game_mgr_fn)(void);
typedef int (__fastcall *uap_get_scene_type_fn)(void *gm);
typedef int (__fastcall *uap_gm_get_my_slot_fn)(void *gm);
typedef void *(__fastcall *uap_get_local_plr_fn)(void);
typedef unsigned char (__fastcall *uap_is_my_ctrl_hlp_fn)(void *ch, unsigned char flag);
typedef unsigned char (__fastcall *uap_plr_is_my_ctrl_fn)(void *ch);
typedef unsigned char (__fastcall *uap_obj_always_loc_fn)(void *obj);
typedef int (__fastcall *uap_obj_get_ctrl_slot_fn)(void *obj);
typedef void (__fastcall *uap_add_party_users_fn)(void *stage, void *users_vec, void *prev_map, void *cur_map, void *arg5, int x, int y);
typedef void (__fastcall *uap_charac_proc_fn)(void *ch);
typedef __int64 (__fastcall *uap_noti9_fn)(__int64 a1, __int64 a2, __int64 a3, __int64 a4);
typedef void (__fastcall *uap_set_cast_substate_fn)(void *ch, int substate, void *target);
typedef void (__fastcall *uap_udp_send_dispatch_fn)(void *udp, unsigned char reliable, int target_slot, void *sender_obj, int flags);

typedef void *(__fastcall *uap_party_get_mem_fn)(void *party, int slot);
typedef int (__fastcall *uap_party_my_slot_fn)(void *party);
typedef unsigned char (__fastcall *uap_party_is_synced_fn)(void *party, int max_retries);
typedef void *(__fastcall *uap_local_get_mem_fn)(void *holder);
typedef void *(__fastcall *uap_pm_get_charac_fn)(void *pm);
typedef void *(__fastcall *uap_game_alloc_fn)(size_t sz);
typedef void (__fastcall *uap_game_free_fn)(void *ptr, size_t sz);
typedef void (__fastcall *uap_vec_init_fn)(void *vec);
typedef void *(__fastcall *uap_vec_emplace_fn)(void *vec, void *where, const int *val);
typedef void (__fastcall *uap_vec_clear_fn)(void *vec);
typedef void (__fastcall *uap_decrypt_int_fn)(const void *enc, int *out_val);
typedef void (__fastcall *uap_decrypt_mem_fn)(void *ptr, int size, unsigned char key, unsigned char flag);
typedef void (__fastcall *uap_set_phases_fn)(void *obj, const void *vec);

typedef void *(__fastcall *uap_cinput_ctor_fn)(void *mem);
typedef void (__fastcall *uap_cinput_set_virt_fn)(void *inp, unsigned char en);
typedef void (__fastcall *uap_init_inp_bind_fn)(void *ch, void *inp, unsigned char is_virtual);
typedef void (__fastcall *uap_charac_set_inp_fn)(void *ch, void *inp);

typedef int (__fastcall *uap_skill_get_max_fn)(void *skill);
typedef int (__fastcall *uap_skill_learn_lv_fn)(void *skill, void *ch, int charac_lv);
typedef unsigned char (__fastcall *uap_skill_bool_fn)(void *skill);
typedef int (__fastcall *uap_skill_get_lv_fn)(void *skill, int tab);
typedef void (__fastcall *uap_skill_set_lv_fn)(void *skill, int tab, int lv);
typedef void *(__fastcall *uap_sm_get_skill_fn)(void *sm, int skill_id);
typedef const BYTE *(__fastcall *uap_skill_enc_id_fn)(void *skill);
typedef unsigned char (__fastcall *uap_skill_usable_fn)(void *skill, void *ch, unsigned char flag);
typedef unsigned char (__fastcall *uap_skill_is_active_fn)(void *skill);
typedef void (__fastcall *uap_skill_set_1b88_fn)(void *skill, unsigned char en);
typedef unsigned char (__fastcall *uap_skill_on_cd_fn)(void *skill);
typedef unsigned char (__fastcall *uap_skill_is_cooltime_fn)(void *skill, unsigned char is_sub);
typedef int (__fastcall *uap_sm_use_skill_fn)(void *sm, int skill_id, void *a3, unsigned char a4, unsigned char a5);
typedef void (__fastcall *uap_sm_queue_skill_fn)(void *sm, int skill_id);
typedef void *(__fastcall *uap_sm_ctor_fn)(void *sm, int cap);
typedef void *(__fastcall *uap_get_sm_fn)(void *ch);

typedef void *(__fastcall *uap_get_obj_mgr_fn)(void);
typedef void *(__fastcall *uap_get_room_objs_fn)(void *mgr, void *obj);
typedef int (__fastcall *uap_obj_list_cnt_fn)(void *list);
typedef void *(__fastcall *uap_obj_list_at_fn)(void *list, int idx);
typedef unsigned char (__fastcall *uap_obj_is_enemy_fn)(void *obj, void *other);
typedef int (__fastcall *uap_obj_get_pos_fn)(void *obj);

typedef unsigned char (__fastcall *uap_map_has_door_fn)(void *map, int dir);
typedef void *(__fastcall *uap_map_door_rect_fn)(void *map, int dir);
typedef unsigned char (__fastcall *uap_obj_in_rect_fn)(void *obj, void *rect);

typedef void *(__fastcall *uap_vtbl_get_ptr_fn)(void *obj);
typedef void *(__fastcall *uap_vtbl_get_skill_fn)(void *ch, int skill_id, int tab);
typedef void (__fastcall *uap_vtbl_rebuild_fn)(void *ch, unsigned char flag);
typedef __int64 (__fastcall *uap_vtbl_get_hp_fn)(void *obj);
typedef void (__fastcall *uap_vtbl_set_hp_fn)(void *obj, __int64 hp, int reason, unsigned char flag);
typedef int (__fastcall *uap_vtbl_get_mp_fn)(void *obj);
typedef void (__fastcall *uap_vtbl_set_mp_fn)(void *obj, int mp, unsigned char flag);
typedef int (__fastcall *uap_vtbl_get_state_fn)(void *obj);
typedef int (__fastcall *uap_vtbl_get_team_fn)(void *obj);
typedef unsigned char (__fastcall *uap_vtbl_is_dead_fn)(void *obj);
typedef void (__fastcall *uap_vtbl_set_pos_fn)(void *obj, int x, int y, unsigned char flag);
typedef void (__fastcall *uap_vtbl_set_dir_fn)(void *obj, int dir);
typedef void (__fastcall *uap_vtbl_set_can_move_fn)(void *ch, int axis, int speed, int diag_speed, unsigned char can_move, int accel, unsigned char f7, unsigned char f8);
typedef int (__fastcall *uap_vtbl_get_dir_fn)(void *ch, int axis);
typedef int (__fastcall *uap_vtbl_get_stat_fn)(void *ch, int kind);
typedef void (__fastcall *uap_vtbl_set_int_fn)(void *ch, int val);
typedef unsigned char (__fastcall *uap_vtbl_use_skill_fn)(void *ch, int skill_id, unsigned char a3, unsigned char a4, unsigned char a5, int a6, unsigned char a7, unsigned char a8, unsigned char a9);
typedef void (__fastcall *uap_vtbl_set_state_fn)(void *ch, int state, void *a3, int a4, unsigned char a5, void *a6, unsigned char a7, unsigned char a8, unsigned char a9);
typedef void (__fastcall *uap_cinematic_upd_fn)(void *cm);
typedef unsigned char (__fastcall *uap_cinematic_sync_fn)(void *cm);
typedef unsigned char (__fastcall *uap_vtbl_bool_fn)(void *obj);
typedef void (__fastcall *uap_vtbl_void_fn)(void *obj);
typedef int (__fastcall *uap_anim_frame_fn)(void *anim);
typedef unsigned char (__fastcall *uap_anim_is_end_fn)(void *anim);
typedef float (__fastcall *uap_anim_get_speed_fn)(void *anim);
typedef void (__fastcall *uap_anim_set_speed_fn)(void *anim, float speed);
typedef void (__fastcall *uap_anim_set_flag_fn)(void *anim, unsigned char flag);
typedef void (__fastcall *uap_vtbl_set_bool_fn)(void *obj, unsigned char flag);
typedef unsigned char (__fastcall *uap_vtbl_set_die_fn)(void *obj, unsigned char die);
typedef int (__fastcall *uap_vtbl_get_int_fn)(void *obj);
typedef unsigned char (__fastcall *uap_vtbl_is_movable_fn)(void *ch, int x, int y);

// Matches 0x143E803C0 reading 8-byte {int key_code; int pad;} entries between
// [provider + 0x40] (begin) and [provider + 0x48] (end).
typedef struct {
    int key_code;
    int pad;
} uap_vkey_entry_t;

typedef struct {
    BYTE              pad0[0x40];
    uap_vkey_entry_t *begin;
    uap_vkey_entry_t *end;
    uap_vkey_entry_t  entries[UAP_MAX_VKEYS];
} uap_key_provider_t;

typedef struct {
    void *proxy;
    int  *first;
    int  *last;
    int  *end;
} uap_vec_int_t;

typedef struct {
    int           skill_id;
    DWORD         refresh_ms;
    DWORD         next_try_tick;
    int           flags;
    unsigned char fail_cnt;
} uap_buff_entry_t;

typedef struct {
    int                active;
    int                skills_ready;
    int                party_slot;
    int                job;
    int                growtype;
    int                second_grow;
    int                level;
    void              *ch;
    void              *pm;
    void              *cinput;
    void              *fake_sm;
    void              *stage;
    void              *cur_map;
    void              *target;
    DWORD              target_lock_until;
    int                target_prev_x;
    int                target_prev_y;
    DWORD              target_prev_tick;
    int                target_vx;
    int                target_vy;
    int                target_aim_x;
    int                target_aim_y;
    int                move_dir_x;
    int                move_dir_y;
    uap_key_provider_t key_prov;
    int                vkey_count;
    int                off_skills[UAP_MAX_SKILLS];
    int                passive_skills[128];
    int                passive_count;
    int                core_buff_sid;
    DWORD              next_buff_try_tick;
    uap_buff_entry_t   buffs[UAP_MAX_BUFFS];
    int                buff_count;
    int                pending_buff_sid;
    int                pending_buff_idx;
    DWORD              pending_buff_since;
    DWORD              pending_buff_until;
    DWORD              buff_global_cd_until;
    int                desired_skill_id;
    DWORD              dead_since_tick;
    DWORD              lp_in_door_since;
    DWORD              skill_fail_until[UAP_MAX_SKILLS];
    DWORD              skill_cast_cd_until[UAP_MAX_SKILLS];
    unsigned char      skill_fail_cnt[UAP_MAX_SKILLS];
    int                off_count;
    int                sub_skill_count;
    int                next_skill_cursor;
    int                want_cast;
    int                pending_cast_dir;
    int                pending_adx;
    int                pending_ady;
    DWORD              pending_until_tick;
    DWORD              want_cast_since;
    int                busy_state;
    DWORD              busy_state_since;
    int                busy_last_sid;
    int                busy_last_idx;
    int                busy_last_frame;
    int                busy_last_x;
    int                busy_last_y;
    DWORD              busy_progress_tick;
    DWORD              busy_confirm_tick;
    int                combat_mode;
    int                skill_burst_rem;
    int                last_fired_sid;
    DWORD              atk_weave_until;
    DWORD              next_skill_ready_tick;
    DWORD              dodge_until_tick;
    DWORD              dodge_cd_until;
    DWORD              backstep_cd_until;
    DWORD              jump_cd_until;
    DWORD              qr_hold_until;
    int                dodge_dir_x;
    int                dodge_dir_y;
    int                want_backstep;
    int                backstep_face_dir;
    int                want_qr;
    __int64            last_hp;
    int                last_cmd_sid;
    int                last_cmd_idx;
    DWORD              last_cmd_tick;
    int                last_pos_x;
    int                last_pos_y;
    int                progress_best_dist;
    DWORD              progress_since_tick;
    DWORD              stuck_since_tick;
    DWORD              avoid_until_tick;
    int                avoid_dir_x;
    int                avoid_dir_y;
    DWORD              atk_state_since;
    DWORD              last_skill_tick;
    DWORD              last_atk_tick;
    DWORD              last_qr_tick;
    DWORD              last_tick_log;
    DWORD              atk_pulse_phase;
    int                log_budget;
    int                tick_log_budget;
    int                sk_diag_logged;
} uap_slot_t;

static BYTE *g_uap_exe = NULL;
static volatile LONG g_uap_installed = 0;
static volatile LONG g_uap_in_dungeon = 0;
static uap_slot_t g_uap_slots[UAP_MAX_SLOTS];
// Zero-initialized fallback for [inp + 0xB8] so CInput::Update -> 0x143FF3310 never dereferences NULL.
static BYTE g_uap_dummy_recorder[0x100];
// Fallback clock for [inp + 0xE8] so CInput::vE0 (0x144E7E417) never dereferences NULL.
static BYTE g_uap_dummy_clock[0x40];
static volatile LONG g_uap_seh_logs = 0;

static uap_plr_is_my_ctrl_fn  g_uap_orig_plr_is_ctrl = NULL;
static uap_add_party_users_fn g_uap_orig_add_party_users = NULL;
static uap_charac_proc_fn     g_uap_orig_charac_proc = NULL;
static uap_noti9_fn           g_uap_orig_noti9 = NULL;
static uap_party_is_synced_fn g_uap_orig_party_sync = NULL;
static uap_cinematic_upd_fn   g_uap_orig_cinematic_upd = NULL;
static uap_cinematic_sync_fn  g_uap_orig_cinematic_sync = NULL;
static uap_get_sm_fn          g_uap_orig_get_sm = NULL;
static uap_sm_use_skill_fn    g_uap_orig_sm_check_cmd = NULL;
static uap_vtbl_use_skill_fn  g_uap_orig_use_skill = NULL;
static uap_set_cast_substate_fn g_uap_orig_set_cast_substate = NULL;
static uap_udp_send_dispatch_fn g_uap_orig_udp_send_dispatch = NULL;
static volatile LONG          g_uap_cmd_diag_logs = 0;
static volatile LONG          g_uap_unstuck_logs = 0;
static volatile LONG          g_uap_dodge_logs = 0;
static volatile LONG          g_uap_buff_target_logs = 0;
static volatile LONG          g_uap_udp_fix_logs = 0;

#define UAP_GUARD_MAX_TRACK 24
typedef struct {
    void    *obj;
    __int64  last_hp;
    int      last_x;
    int      last_y;
    int      last_z;
    int      last_state;
    DWORD    stuck_since;
    DWORD    last_fix_tick;
    int      fix_count;
} uap_mon_guard_t;

typedef struct {
    void  *obj;
    DWORD  first_seen;
} uap_po_guard_t;

static void           *g_uap_guard_map = NULL;
static DWORD           g_uap_guard_last_scan = 0;
static DWORD           g_uap_guard_all_idle_since = 0;
static uap_mon_guard_t g_uap_mon_guards[UAP_GUARD_MAX_TRACK];
static uap_po_guard_t  g_uap_po_guards[UAP_GUARD_MAX_TRACK];
static volatile LONG   g_uap_softlock_logs = 0;

static void uap_reset_softlock_guard(void)
{
    g_uap_guard_map = NULL;
    g_uap_guard_last_scan = 0;
    g_uap_guard_all_idle_since = 0;
    memset(g_uap_mon_guards, 0, sizeof(g_uap_mon_guards));
    memset(g_uap_po_guards, 0, sizeof(g_uap_po_guards));
}

static void uap_log(const char *fmt, ...)
{
    if (g_log == NULL) {
        return;
    }
    EnterCriticalSection(&g_cs);
    va_list args;
    va_start(args, fmt);
    vfprintf(g_log, fmt, args);
    va_end(args);
    fflush(g_log);
    LeaveCriticalSection(&g_cs);
}

static int uap_decrypt_read(const BYTE *enc)
{
    int v = 0;
    ((uap_decrypt_int_fn)(g_uap_exe + UAP_FN_DECRYPT_INT_RVA))(enc, &v);
    return v;
}

static void uap_read_can_move_flags(void *ch, int *out_x, int *out_y)
{
    uap_decrypt_mem_fn fn_dec = (uap_decrypt_mem_fn)(g_uap_exe + UAP_FN_DECRYPT_MEM_RVA);
    BYTE *px = (BYTE *)ch + 0x58C8;
    BYTE *py = (BYTE *)ch + 0x58D8;
    fn_dec(px, 1, 0x14, 1);
    fn_dec(py, 1, 0x14, 1);
    if (out_x != NULL) *out_x = (int)(*px);
    if (out_y != NULL) *out_y = (int)(*py);
}

static void uap_ensure_walk_enabled(void *ch)
{
    if (ch == NULL) {
        return;
    }
    void **vt = *(void ***)ch;
    int cmx = 0, cmy = 0;
    uap_read_can_move_flags(ch, &cmx, &cmy);
    int cur_sx = uap_decrypt_read((const BYTE *)ch + 0x5888);
    int cur_sy = uap_decrypt_read((const BYTE *)ch + 0x5890);
    int cur_ms = uap_decrypt_read((const BYTE *)ch + 0x58F0);
    if (cmx == 0 || cmy == 0 || cur_sx < 320 || cur_sy < 170) {
        int sx = uap_decrypt_read((const BYTE *)ch + 0x5B84);
        int dx = uap_decrypt_read((const BYTE *)ch + 0x5B8C);
        int sy = uap_decrypt_read((const BYTE *)ch + 0x5B94) / 2;
        int dy = uap_decrypt_read((const BYTE *)ch + 0x5B9C) / 2;
        if (sx < 340 || sx > 2000) sx = 340;
        if (dx < 250 || dx > 2000) dx = 250;
        if (sy < 180 || sy > 2000) sy = 180;
        if (dy < 135 || dy > 2000) dy = 135;
        uap_vtbl_set_can_move_fn fn_scm = (uap_vtbl_set_can_move_fn)vt[0x1508 / sizeof(void *)];
        fn_scm(ch, 0, sx, dx, 1, 0, 0, 0);
        fn_scm(ch, 1, sy, dy, 1, 0, 0, 0);
    }
    if (cur_ms < 1300 || cur_ms > 3000) {
        ((uap_vtbl_set_int_fn)vt[0x1808 / sizeof(void *)])(ch, 1380);
    }
}

static void *uap_get_local_pm(void)
{
    void *holder = *(void **)(g_uap_exe + UAP_GLOBAL_LOCAL_PARTY_RVA);
    if (holder == NULL) {
        return NULL;
    }
    return ((uap_local_get_mem_fn)(g_uap_exe + UAP_FN_LOCAL_GET_MEM_RVA))(holder);
}

static int uap_get_scene_type(void)
{
    void *gm = ((uap_get_game_mgr_fn)(g_uap_exe + UAP_FN_GET_GAME_MGR_RVA))();
    if (gm == NULL) {
        return 0;
    }
    return ((uap_get_scene_type_fn)(g_uap_exe + UAP_FN_GET_SCENE_TYPE_RVA))(gm);
}

static void uap_clear_keys(uap_slot_t *s)
{
    s->vkey_count = 0;
    s->key_prov.begin = s->key_prov.entries;
    s->key_prov.end = s->key_prov.entries;
}

static void uap_press_key(uap_slot_t *s, int vkey)
{
    if (s->vkey_count < UAP_MAX_VKEYS) {
        s->key_prov.entries[s->vkey_count].key_code = vkey;
        s->key_prov.entries[s->vkey_count].pad = 0;
        s->vkey_count++;
        s->key_prov.begin = s->key_prov.entries;
        s->key_prov.end = &s->key_prov.entries[s->vkey_count];
    }
}

static void uap_wire_virtual_provider(uap_slot_t *s, void *inp)
{
    if (inp == NULL) {
        return;
    }
    s->key_prov.begin = s->key_prov.entries;
    s->key_prov.end = &s->key_prov.entries[s->vkey_count];
    *(void **)((BYTE *)inp + 0x90) = &s->key_prov;
    ((BYTE *)inp)[0x98] = 1;
    ((BYTE *)inp)[0x99] = 1;
}

static void uap_flush_cinput(uap_slot_t *s)
{
    void *inp = s->cinput;
    if (inp == NULL) {
        return;
    }
    if (*(void **)((BYTE *)inp + 0xB8) == NULL) {
        *(void **)((BYTE *)inp + 0xB8) = (void *)g_uap_dummy_recorder;
    }
    if (*(void **)((BYTE *)inp + 0xE8) == NULL) {
        *(void **)((BYTE *)inp + 0xE8) = (void *)g_uap_dummy_clock;
    }
    if (*(void **)((BYTE *)inp + 0xE8) == (void *)g_uap_dummy_clock) {
        *(DWORD *)(g_uap_dummy_clock + 0x10) = GetTickCount();
    }
    uap_wire_virtual_provider(s, inp);
    void **ivt = *(void ***)inp;
    ((uap_vtbl_void_fn)ivt[0x08 / sizeof(void *)])(inp);
}

static int uap_find_slot_by_ch(void *ch)
{
    if (ch == NULL) {
        return -1;
    }
    for (int i = 0; i < UAP_MAX_SLOTS; i++) {
        if (g_uap_slots[i].active && g_uap_slots[i].ch == ch) {
            return i;
        }
    }
    return -1;
}

static int uap_is_dungeon_ai(void *ch)
{
    if (!g_uap_in_dungeon || ch == NULL || g_uap_exe == NULL) {
        return 0;
    }
    void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
    if (ch == lp) {
        return 0;
    }
    int idx = uap_find_slot_by_ch(ch);
    if (idx < 0) {
        return 0;
    }
    void *inp = *(void **)((BYTE *)ch + 0x14540);
    return (inp != NULL && inp == g_uap_slots[idx].cinput) ? 1 : 0;
}

static unsigned char __fastcall hook_uap_is_my_control(void *ch)
{
    if (ch == NULL) {
        return 0;
    }
    void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
    if (ch == lp) {
        return 1;
    }
    if (uap_is_dungeon_ai(ch)) {
        return 1;
    }
    return ((uap_is_my_ctrl_hlp_fn)(g_uap_exe + UAP_FN_IS_MY_CTRL_HLP_RVA))(ch, 1);
}

static unsigned char __fastcall hook_uap_plr_is_my_control(void *ch)
{
    if (ch != NULL && uap_is_dungeon_ai(ch)) {
        return 1;
    }
    return g_uap_orig_plr_is_ctrl(ch);
}

#define UAP_PM_ACTOR_ID_OFF  0xC8u
#define UAP_AI_ACTOR_MIN     20001u
#define UAP_AI_ACTOR_MAX     29998u

static unsigned short uap_pm_actor_id(void *pm)
{
    if (pm == NULL) {
        return 0;
    }
    __try {
        return *(const unsigned short *)((const BYTE *)pm + UAP_PM_ACTOR_ID_OFF);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
}

static int uap_pm_is_ai(void *pm)
{
    unsigned short aid = uap_pm_actor_id(pm);
    return (aid >= UAP_AI_ACTOR_MIN && aid <= UAP_AI_ACTOR_MAX) ? 1 : 0;
}

static int uap_is_ai_party_slot(int pslot)
{
    if (pslot < 0 || pslot >= 8) {
        return 0;
    }
    for (int i = 0; i < UAP_MAX_SLOTS; i++) {
        if (g_uap_slots[i].active && g_uap_slots[i].party_slot == pslot) {
            return 1;
        }
    }
    return 0;
}

static int uap_party_slot_is_ai_live(int pslot)
{
    if (pslot < 0 || pslot >= 8) {
        return 0;
    }
    if (uap_is_ai_party_slot(pslot)) {
        return 1;
    }
    if (g_uap_in_dungeon == 0 && g_uap_exe != NULL) {
        __try {
            void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
            void *local_pm = uap_get_local_pm();
            if (party != NULL) {
                uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
                void *pm = fn_get(party, pslot);
                if (pm != NULL && pm != local_pm && uap_pm_is_ai(pm)) {
                    return 1;
                }
            }
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            return 0;
        }
    }
    return 0;
}

static unsigned char __fastcall hook_uap_obj_is_my_control(void *obj)
{
    if (obj == NULL) {
        return 0;
    }
    if (((uap_obj_always_loc_fn)(g_uap_exe + UAP_FN_OBJ_ALWAYS_LOC_RVA))(obj) != 0) {
        return 1;
    }
    void *gm = ((uap_get_game_mgr_fn)(g_uap_exe + UAP_FN_GET_GAME_MGR_RVA))();
    int my_slot = (gm != NULL) ? ((uap_gm_get_my_slot_fn)(g_uap_exe + UAP_FN_GM_GET_MY_SLOT_RVA))(gm) : 0;
    int owner_slot = ((uap_obj_get_ctrl_slot_fn)(g_uap_exe + UAP_FN_OBJ_GET_CTRL_SL_RVA))(obj);
    if (owner_slot == my_slot) {
        return 1;
    }
    if (uap_party_slot_is_ai_live(owner_slot)) {
        return 1;
    }
    return 0;
}

static void uap_ensure_private_cinput(uap_slot_t *s, void *ch, void *lp)
{
    void *lp_rec = NULL;
    void *lp_clk = NULL;
    if (lp != NULL) {
        void *lp_inp = *(void **)((BYTE *)lp + 0x14540);
        if (lp_inp != NULL) {
            lp_rec = *(void **)((BYTE *)lp_inp + 0xB8);
            lp_clk = *(void **)((BYTE *)lp_inp + 0xE8);
        }
    }
    void *rec = (lp_rec != NULL) ? lp_rec : (void *)g_uap_dummy_recorder;
    void *clk = (lp_clk != NULL) ? lp_clk : (void *)g_uap_dummy_clock;
    void *prev_cinput = s->cinput;
    void *cur = *(void **)((BYTE *)ch + 0x14540);
    uap_cinput_set_virt_fn fn_set_virt = (uap_cinput_set_virt_fn)(g_uap_exe + UAP_FN_CINPUT_SET_VIRT_RVA);
    uap_init_inp_bind_fn fn_init_bind = (uap_init_inp_bind_fn)(g_uap_exe + UAP_FN_INIT_INP_BIND_RVA);

    if (cur == NULL) {
        void *inp = ((uap_game_alloc_fn)(g_uap_exe + UAP_FN_GAME_ALLOC_RVA))(0x108);
        if (inp == NULL) {
            return;
        }
        memset(inp, 0, 0x108);
        ((uap_cinput_ctor_fn)(g_uap_exe + UAP_FN_CINPUT_CTOR_RVA))(inp);
        *(DWORD *)((BYTE *)inp + 0x40) = 600;
        *(void **)((BYTE *)inp + 0xB8) = rec;
        *(void **)((BYTE *)inp + 0xE8) = clk;
        fn_set_virt(inp, 1);
        fn_init_bind(ch, inp, 1);
        void **vt = *(void ***)ch;
        ((uap_charac_set_inp_fn)vt[0x20A0 / sizeof(void *)])(ch, inp);
        fn_set_virt(inp, 1);
        s->cinput = inp;
    } else {
        s->cinput = cur;
        if (*(void **)((BYTE *)cur + 0xB8) == NULL) {
            *(void **)((BYTE *)cur + 0xB8) = rec;
        }
        if (*(void **)((BYTE *)cur + 0xE8) == NULL) {
            *(void **)((BYTE *)cur + 0xE8) = clk;
        }
        fn_set_virt(cur, 1);
        if (cur != prev_cinput) {
            *(DWORD *)((BYTE *)cur + 0x40) = 600;
            fn_init_bind(ch, cur, 1);
        }
    }
    uap_wire_virtual_provider(s, s->cinput);
}

// Primary self/party damage buff skill IDs verified from US100 skills.generated.json.
static int uap_core_buff_skill_id(int job, int grow)
{
    switch (job) {
    case 0: // M.Slayer
        switch (grow) {
        case 1: return 38;  // overdrive
        case 2: return 18;  // ghoststep
        case 3: return 76;  // frenzy
        case 4: return 47;  // wavemark
        case 5: return 290; // spiritconversion
        }
        break;
    case 1: // F.Fighter
        switch (grow) {
        case 1: return 30;  // lightenchantweapon
        case 2: return 37;  // slowdownpowerup
        case 3: return 43;  // doublethrow
        case 4: return 50;  // definitegrab
        }
        break;
    case 2: // M.Gunner
        switch (grow) {
        case 1: return 60;  // revolvercriticaldamageup
        case 2: return 62;  // subweaponstuckdown
        case 3: return 46;  // robotics
        case 4: return 261; // overcharge
        case 5: return 365; // activation
        }
        break;
    case 3: // F.Mage
        switch (grow) {
        case 1: return 29;  // elementalchain
        case 2: return 81;  // summonmonsterreckless
        case 3: return 40;  // chaserautocreate
        case 4: return 41;  // mpregenrateup
        case 5: return 335; // forbiddencurse
        }
        break;
    case 4: // M.Priest
        switch (grow) {
        case 1: return 45;  // gloriousbless
        case 2: return 13;  // willdriver
        case 3: return 47;  // chakraofpassion
        case 4: return 252; // metamorphosis
        }
        break;
    case 5: // F.Gunner
        switch (grow) {
        case 1: return 60;  // revolvercriticaldamageup
        case 2: return 62;  // subweaponstuckdown
        case 3: return 46;  // robotics
        case 4: return 261; // overcharge
        }
        break;
    case 6: // Thief
        switch (grow) {
        case 1: return 235; // shakedown
        case 2: return 50;  // darkritual
        case 3: return 85;  // firehide
        case 4: return 101; // assasinsattitude
        }
        break;
    case 7: // M.Fighter
        switch (grow) {
        case 1: return 36;  // lighttoleranceup
        case 2: return 37;  // slowdownpowerup
        case 3: return 43;  // doublethrow
        case 4: return 50;  // definitegrab
        }
        break;
    case 8: // M.Mage
        switch (grow) {
        case 1: return 28;  // manaburst
        case 2: return 31;  // resonance
        case 3: return 119; // bloodburn
        case 4: return 75;  // windiness
        case 5: return 98;  // delusion
        }
        break;
    case 11: // F.Slayer
        switch (grow) {
        case 1: return 14;  // overdrive
        case 2: return 76;  // congest
        case 3: return 32;  // frenzy
        case 4: return 84;  // fivecircle
        case 5: return 281; // trace
        }
        break;
    case 12: // Knight
        switch (grow) {
        case 1: return 41;  // warcry
        case 2: return 80;  // brainstorm
        case 3: return 114; // faithful
        case 4: return 137; // foodfighting
        }
        break;
    case 13: // Demonic Lancer
        switch (grow) {
        case 1: return 56;  // demoniclancerelease
        case 2: return 11;  // auralance
        case 3: return 72;  // manaextract
        case 4: return 94;  // darkness
        }
        break;
    case 14: // F.Priest
        switch (grow) {
        case 1: return 14;  // blessofcourage
        case 2: return 44;  // fanaticism
        case 3: return 57;  // prayfororacle
        case 4: return 82;  // thesevendeadlysins
        }
        break;
    case 15: // Gunblader
        switch (grow) {
        case 1: return 62;  // tacticscommand
        case 2: return 46;  // missionstart
        case 3: return 24;  // theveteran
        case 4: return 88;  // corepraxis
        }
        break;
    // Note: job 9 (Dark Knight) has no standalone active buff skill; its combo
    // mechanics and weapon masteries are restored via passive_skills[] after RebuildStats.
    }
    return 0;
}

static int uap_is_magic_class(int job, int grow)
{
    switch (job) {
    case 0: return (grow == 2 || grow == 4);
    case 1: return (grow == 1 || grow == 3);
    case 2: return (grow == 3 || grow == 4);
    case 3: return 1;
    case 4: return (grow == 1 || grow == 3 || grow == 4);
    case 5: return (grow == 3 || grow == 4);
    case 6: return (grow == 2 || grow == 3);
    case 7: return (grow == 1 || grow == 3);
    case 8: return (grow == 1 || grow == 2 || grow == 5);
    case 9:
    case 10: return 1;
    case 11: return (grow == 2);
    case 12: return (grow == 2);
    case 13: return (grow == 3 || grow == 4);
    case 14: return (grow == 1 || grow == 3 || grow == 4);
    case 15: return (grow == 4);
    }
    return 0;
}

static int uap_wants_indomitable_spirit(int job, int grow)
{
    switch (job) {
    case 0: return (grow == 2 || grow == 4);
    case 1: return (grow == 1);
    case 2: return (grow == 3);
    case 3: return 1;
    case 4: return (grow == 1 || grow == 3);
    case 5: return (grow == 3);
    case 6: return (grow == 2 || grow == 3);
    case 7: return (grow == 1);
    case 8: return (grow == 1 || grow == 2 || grow == 5);
    case 12: return (grow == 2);
    case 14: return (grow == 1 || grow == 3);
    }
    return 0;
}

static int uap_is_buff_sid(const uap_slot_t *s, int sid)
{
    if (s == NULL || sid <= 0) {
        return -1;
    }
    for (int i = 0; i < s->buff_count; i++) {
        if (s->buffs[i].skill_id == sid) {
            return i;
        }
    }
    return -1;
}

static void uap_add_buff(uap_slot_t *s, void *ch, int lv, int sid, DWORD refresh_ms, int flags)
{
    if (s == NULL || ch == NULL || sid <= 0 || s->buff_count >= UAP_MAX_BUFFS) {
        return;
    }
    if (uap_is_buff_sid(s, sid) >= 0) {
        return;
    }
    void **vt = *(void ***)ch;
    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
    uap_skill_learn_lv_fn fn_learn_lv = (uap_skill_learn_lv_fn)(g_uap_exe + UAP_FN_SKILL_LEARN_LV_RVA);
    uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
    uap_skill_set_1b88_fn fn_set_1b88 = (uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA);

    void *sk = fn_get_sk(ch, sid, 1);
    if (sk == NULL) {
        return;
    }
    int sk_type = uap_decrypt_read((const BYTE *)sk + 0x270);
    if (sk_type != 0 || ((BYTE *)sk)[0x1D5D] == 0) {
        return;
    }
    int want_lv = fn_learn_lv(sk, ch, lv);
    if (want_lv <= 0 && (sid == UAP_SKILL_ANCIENT_MEMORY || sid == UAP_SKILL_INDOMITABLE)) {
        int req_lv = uap_decrypt_read((const BYTE *)sk + 0x1F8);
        if (req_lv <= lv) {
            want_lv = lv / 5;
            if (want_lv < 1) want_lv = 1;
            if (want_lv > 10) want_lv = 10;
        }
    }
    if (want_lv <= 0) {
        return;
    }
    if (want_lv > 60) {
        want_lv = 60;
    }
    fn_set(sk, 0, want_lv);
    fn_set(sk, 1, want_lv);
    fn_set_1b88(sk, 1);

    uap_buff_entry_t *b = &s->buffs[s->buff_count++];
    b->skill_id = sid;
    b->refresh_ms = refresh_ms;
    b->next_try_tick = 0;
    b->flags = flags;
    b->fail_cnt = 0;
}

static void uap_build_buff_list(uap_slot_t *s, void *ch, int lv)
{
    int job = s->job;
    int grow = s->growtype;
    s->buff_count = 0;
    s->pending_buff_sid = 0;
    s->pending_buff_idx = -1;
    s->pending_buff_since = 0;
    s->pending_buff_until = 0;
    s->buff_global_cd_until = 0;

    // 1. Party-first buffers & synergy classes.
    if (job == 4 && grow == 1) { // M.Crusader
        uap_add_buff(s, ch, lv, 45,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 20,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 19,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 21,  55000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_ALLY_TARGET);
        uap_add_buff(s, ch, lv, 22,  30000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 23,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 240, 25000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_ALLY_TARGET);
        uap_add_buff(s, ch, lv, 26,  25000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
        uap_add_buff(s, ch, lv, 239, 30000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 14 && grow == 1) { // F.Crusader / Seraph
        uap_add_buff(s, ch, lv, 14,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 21,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 28,  24000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 24,  22000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 3,   12000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
        uap_add_buff(s, ch, lv, 32,  28000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 3 && grow == 5) { // Enchantress
        uap_add_buff(s, ch, lv, 335, 55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 330, 45000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_ALLY_TARGET);
        uap_add_buff(s, ch, lv, 337, 20000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 413, 25000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 367, 15000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 1 && grow == 1) { // F.Nen
        uap_add_buff(s, ch, lv, 30,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 36,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 42,  25000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 7 && grow == 1) { // M.Nen
        uap_add_buff(s, ch, lv, 36,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 30,  55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 42,  25000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 4 && grow == 2) { // Monk
        uap_add_buff(s, ch, lv, 13,  45000u, UAP_BUFF_FLAG_PARTY);
    } else if (job == 12 && grow == 3) { // Paladin / Lightbringer
        uap_add_buff(s, ch, lv, 114, 55000u, UAP_BUFF_FLAG_PARTY);
        uap_add_buff(s, ch, lv, 122, 28000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    }

    // 2. Class core self buff (deduplicated against party buffs above).
    int core_sid = uap_core_buff_skill_id(job, grow);
    if (core_sid > 0) {
        uap_add_buff(s, ch, lv, core_sid, 55000u, UAP_BUFF_FLAG_SELF);
    }

    // 3. Profession secondary self/party buffs.
    if (job == 0 && grow == 3) { // Berserker
        uap_add_buff(s, ch, lv, 278, 45000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 0 && grow == 1) { // Blade Master
        uap_add_buff(s, ch, lv, 3,   40000u, UAP_BUFF_FLAG_SELF);
    } else if ((job == 1 || job == 7) && grow == 2) { // Striker
        uap_add_buff(s, ch, lv, 20,  30000u, UAP_BUFF_FLAG_SELF);
    } else if ((job == 1 || job == 7) && grow == 3) { // Brawler
        uap_add_buff(s, ch, lv, 38,  50000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 3) { // F.Mage
        uap_add_buff(s, ch, lv, 37,  45000u, UAP_BUFF_FLAG_SELF);
        if (grow >= 1 && grow <= 4) {
            uap_add_buff(s, ch, lv, 2, 35000u, UAP_BUFF_FLAG_SELF);
        }
    } else if (job == 4 && grow == 4) { // Avenger
        uap_add_buff(s, ch, lv, 131, 45000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 6) { // Thief
        uap_add_buff(s, ch, lv, 22,  45000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 8 && grow == 1) { // ElemBomber
        uap_add_buff(s, ch, lv, 19,  45000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 11 && grow == 1) { // Sword Master
        uap_add_buff(s, ch, lv, 11,  40000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 12 && grow == 1) { // Elven Knight
        uap_add_buff(s, ch, lv, 40,  40000u, UAP_BUFF_FLAG_SELF);
    } else if (job == 14 && grow != 1) { // Other F.Priest subclasses
        uap_add_buff(s, ch, lv, 3,   18000u, UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_HEAL);
    } else if (job == 15) { // Gunblader
        uap_add_buff(s, ch, lv, 54,  40000u, UAP_BUFF_FLAG_SELF);
    }

    // 4. Universal profession-matched buffs: Ancient Memory (176) & Indomitable Spirit (180).
    if (uap_is_magic_class(job, grow)) {
        uap_add_buff(s, ch, lv, UAP_SKILL_ANCIENT_MEMORY, 30000u, UAP_BUFF_FLAG_SELF);
    }
    if (uap_wants_indomitable_spirit(job, grow)) {
        uap_add_buff(s, ch, lv, UAP_SKILL_INDOMITABLE, 35000u, UAP_BUFF_FLAG_SELF);
    }

    s->core_buff_sid = (s->buff_count > 0) ? s->buffs[0].skill_id : 0;
}

static void uap_scale_and_collect_skills(uap_slot_t *s, void *ch)
{
    void **vt = *(void ***)ch;
    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
    uap_skill_learn_lv_fn fn_learn_lv = (uap_skill_learn_lv_fn)(g_uap_exe + UAP_FN_SKILL_LEARN_LV_RVA);
    uap_skill_bool_fn fn_is_awak = (uap_skill_bool_fn)(g_uap_exe + UAP_FN_SKILL_IS_AWAK_RVA);
    uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
    uap_skill_set_1b88_fn fn_set_1b88 = (uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA);
    int lv = (s->level > 0 && s->level <= 200) ? s->level : 50;
    int grow = s->growtype;
    int sub_ids[UAP_MAX_SKILLS];
    int base_ids[UAP_MAX_SKILLS];
    int sub_cnt = 0;
    int base_cnt = 0;

    s->off_count = 0;
    s->passive_count = 0;
    s->sub_skill_count = 0;
    s->next_skill_cursor = 0;
    s->desired_skill_id = 0;
    s->next_buff_try_tick = 0;
    memset(s->skill_fail_until, 0, sizeof(s->skill_fail_until));
    uap_build_buff_list(s, ch, lv);

    // Scan combat/class skill IDs 1..519 (includes >=500 awakening/mastery passives up to 511,
    // while excluding system tagin/tagout skills 504/505).
    // Note: Remote party CUserCharac objects never receive NOTI 19, so CSkillManager's
    // [sm + 0xB0] table stays -1; use CUserCharac::GetSkill (vtable+0x1DB0, tab=1) directly
    // just like CUserCharac::UseSkill (0x143D698F5).
    for (int id = 1; id < 520; id++) {
        if (id == 504 || id == 505) {
            continue;
        }
        // Exclude Holy Ghost Mace (sid=258) on M.Crusader (job=4, grow=1) so
        // Glorious Bless (sid=45) and party-buffer mode remain enabled.
        if (s->job == 4 && grow == 1 && id == 258) {
            void *sk = fn_get_sk(ch, 258, 1);
            if (sk != NULL) {
                fn_set(sk, 0, 0);
                fn_set(sk, 1, 0);
            }
            continue;
        }
        void *sk = fn_get_sk(ch, id, 1);
        if (sk == NULL) {
            continue;
        }
        // Native learnability check (0x143EDE000): validates required level, growtype,
        // second_growtype/awakening tier, and per-level scaling so foreign-subclass skills
        // return 0 and are never added to off_skills.
        int want_lv = fn_learn_lv(sk, ch, lv);
        int base_max = uap_decrypt_read((const BYTE *)sk + 0x2B0);
        if (want_lv <= 0 && grow == 0) {
            if (base_max > 0) {
                int req_lv = uap_decrypt_read((const BYTE *)sk + 0x1F8);
                if (req_lv <= lv) {
                    want_lv = (base_max <= 1) ? 1 : ((base_max * lv + 99) / 100);
                    if (want_lv < 1) want_lv = 1;
                    if (want_lv > base_max) want_lv = base_max;
                }
            }
        }
        if (want_lv <= 0) {
            continue;
        }
        if (want_lv > 60) {
            want_lv = 60;
        }
        // True skill type at [sk + 0x270] (CSkillData + 0x120): 0 = [active], 1 = [passive].
        int sk_type = uap_decrypt_read((const BYTE *)sk + 0x270);
        // Set both tab 0 and tab 1 for all verified own-class skills (active + passives).
        fn_set(sk, 0, want_lv);
        fn_set(sk, 1, want_lv);

        if (id == UAP_SKILL_QUICK_REBOUND || id == UAP_SKILL_BACKSTEP || id == 175 || id == 190 ||
            id == UAP_SKILL_ANCIENT_MEMORY || id == UAP_SKILL_INDOMITABLE || uap_is_buff_sid(s, id) >= 0) {
            if (uap_is_buff_sid(s, id) >= 0 && sk_type == 0) {
                fn_set_1b88(sk, 1);
            }
            continue;
        }
        if (sk_type != 0) {
            if (s->passive_count < 128) {
                s->passive_skills[s->passive_count++] = id;
            }
            continue;
        }
        if (((BYTE *)sk)[0x1D5D] == 0) {
            continue;
        }
        fn_set_1b88(sk, 1);
        int is_awak = (int)fn_is_awak(sk);
        if (is_awak != 0 || (grow > 0 && base_max == 0)) {
            if (sub_cnt < UAP_MAX_SKILLS) {
                sub_ids[sub_cnt++] = id;
            }
        } else {
            if (base_cnt < UAP_MAX_SKILLS) {
                base_ids[base_cnt++] = id;
            }
        }
    }

    // Prioritize subclass & awakening skills (higher-tier first), then base-class actives.
    for (int i = sub_cnt - 1; i >= 0 && s->off_count < UAP_MAX_SKILLS; i--) {
        s->off_skills[s->off_count++] = sub_ids[i];
    }
    s->sub_skill_count = s->off_count;
    for (int i = 0; i < base_cnt && s->off_count < UAP_MAX_SKILLS; i++) {
        s->off_skills[s->off_count++] = base_ids[i];
    }

    // Safety fallback only if no skills matched above (e.g. unusual unadvanced character).
    if (s->off_count == 0) {
        for (int id = 1; id < 500; id++) {
            if (s->job == 4 && grow == 1 && id == 258) {
                void *sk = fn_get_sk(ch, 258, 1);
                if (sk != NULL) {
                    fn_set(sk, 0, 0);
                    fn_set(sk, 1, 0);
                }
                continue;
            }
            if (id == UAP_SKILL_QUICK_REBOUND || id == UAP_SKILL_BACKSTEP || id == 175 || id == 190 ||
                id == UAP_SKILL_ANCIENT_MEMORY || id == UAP_SKILL_INDOMITABLE || uap_is_buff_sid(s, id) >= 0) {
                continue;
            }
            void *sk = fn_get_sk(ch, id, 1);
            if (sk == NULL) {
                continue;
            }
            int sk_type = uap_decrypt_read((const BYTE *)sk + 0x270);
            if (sk_type != 0 || ((BYTE *)sk)[0x1D5D] == 0) {
                continue;
            }
            if (grow > 0) {
                int base_max = uap_decrypt_read((const BYTE *)sk + 0x2B0);
                int grow_max = (grow >= 0 && grow < 6) ? uap_decrypt_read((const BYTE *)sk + 0x2B0 + grow * 8) : 0;
                if (grow_max <= 0 && base_max <= 0) {
                    continue;
                }
            }
            fn_set(sk, 0, 1);
            fn_set(sk, 1, 1);
            fn_set_1b88(sk, 1);
            if (s->off_count < UAP_MAX_SKILLS) {
                s->off_skills[s->off_count++] = id;
            }
        }
    }

    // Ensure Quick Rebound (46 / 190) and Backstep (169) are leveled on both tabs.
    void *qr = fn_get_sk(ch, UAP_SKILL_QUICK_REBOUND, 1);
    if (qr != NULL) {
        fn_set(qr, 0, 1);
        fn_set(qr, 1, 1);
        fn_set_1b88(qr, 1);
    }
    void *qr190 = fn_get_sk(ch, 190, 1);
    if (qr190 != NULL) {
        fn_set(qr190, 0, 1);
        fn_set(qr190, 1, 1);
        fn_set_1b88(qr190, 1);
    }
    void *bs = fn_get_sk(ch, UAP_SKILL_BACKSTEP, 1);
    if (bs != NULL) {
        fn_set(bs, 0, 1);
        fn_set(bs, 1, 1);
    }
    s->skills_ready = 1;
}

static void uap_sync_phases(void *ch, void *lp)
{
    if (ch == NULL || lp == NULL) {
        return;
    }
    BYTE *lp_beg = *(BYTE **)((BYTE *)lp + 0xE20);
    BYTE *lp_end = *(BYTE **)((BYTE *)lp + 0xE28);
    if (lp_beg == NULL || lp_end <= lp_beg) {
        return;
    }
    BYTE *ch_beg = *(BYTE **)((BYTE *)ch + 0xE20);
    BYTE *ch_end = *(BYTE **)((BYTE *)ch + 0xE28);
    if (ch_beg == NULL || ch_end <= ch_beg || ch_beg[0] != lp_beg[0]) {
        ((uap_set_phases_fn)(g_uap_exe + UAP_FN_OBJ_SET_PHASES_RVA))(ch, (const BYTE *)lp + 0xE18);
    }
}

static void uap_reset_all_slots(int in_dungeon)
{
    uap_reset_softlock_guard();
    InterlockedExchange(&g_uap_in_dungeon, in_dungeon ? 1 : 0);
    for (int i = 0; i < UAP_MAX_SLOTS; i++) {
        uap_clear_keys(&g_uap_slots[i]);
        g_uap_slots[i].target = NULL;
        g_uap_slots[i].target_lock_until = 0;
        g_uap_slots[i].move_dir_x = 0;
        g_uap_slots[i].move_dir_y = 0;
        if (!in_dungeon) {
            void *saved_sm = g_uap_slots[i].fake_sm;
            void *inp = g_uap_slots[i].cinput;
            if (inp != NULL) {
                __try {
                    *(void **)((BYTE *)inp + 0x90) = NULL;
                    ((BYTE *)inp)[0x98] = 0;
                    ((BYTE *)inp)[0x99] = 0;
                    ((uap_cinput_set_virt_fn)(g_uap_exe + UAP_FN_CINPUT_SET_VIRT_RVA))(inp, 0);
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                }
            }
            memset(&g_uap_slots[i], 0, sizeof(g_uap_slots[i]));
            g_uap_slots[i].fake_sm = saved_sm;
            g_uap_slots[i].last_cmd_idx = -1;
            g_uap_slots[i].busy_last_idx = -1;
            g_uap_slots[i].pending_buff_idx = -1;
            g_uap_slots[i].combat_mode = UAP_COMBAT_SKILL_WINDOW;
            g_uap_slots[i].skill_burst_rem = 1;
        } else {
            g_uap_slots[i].want_cast = 0;
            g_uap_slots[i].want_cast_since = 0;
            g_uap_slots[i].want_backstep = 0;
            g_uap_slots[i].want_qr = 0;
            g_uap_slots[i].pending_buff_sid = 0;
            g_uap_slots[i].pending_buff_idx = -1;
            g_uap_slots[i].pending_buff_until = 0;
            g_uap_slots[i].buff_global_cd_until = 0;
            g_uap_slots[i].busy_state = 0;
            g_uap_slots[i].busy_state_since = 0;
            g_uap_slots[i].busy_last_sid = 0;
            g_uap_slots[i].busy_last_idx = -1;
            g_uap_slots[i].qr_hold_until = 0;
            g_uap_slots[i].dodge_until_tick = 0;
            g_uap_slots[i].combat_mode = UAP_COMBAT_SKILL_WINDOW;
            g_uap_slots[i].skill_burst_rem = 1;
            g_uap_slots[i].last_cmd_sid = 0;
            g_uap_slots[i].last_cmd_idx = -1;
        }
    }
}

static void uap_ensure_fake_sm(uap_slot_t *s)
{
    if (s == NULL || s->fake_sm != NULL || g_uap_exe == NULL) {
        return;
    }
    __try {
        void *sm = ((uap_game_alloc_fn)(g_uap_exe + UAP_FN_GAME_ALLOC_RVA))(0x1B8);
        if (sm != NULL) {
            memset(sm, 0, 0x1B8);
            ((uap_sm_ctor_fn)(g_uap_exe + UAP_FN_SM_CTOR_RVA))(sm, 0x200);
            s->fake_sm = sm;
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

static int uap_find_slot_by_fake_sm(void *sm)
{
    if (sm == NULL) {
        return -1;
    }
    for (int i = 0; i < UAP_MAX_SLOTS; i++) {
        if (g_uap_slots[i].active && g_uap_slots[i].fake_sm == sm) {
            return i;
        }
    }
    return -1;
}

static int uap_find_skill_idx(const uap_slot_t *s, int skill_id)
{
    if (s == NULL || skill_id <= 0) {
        return -1;
    }
    for (int i = 0; i < s->off_count; i++) {
        if (s->off_skills[i] == skill_id) {
            return i;
        }
    }
    return -1;
}

static void uap_mark_skill_failed(uap_slot_t *s, int idx, DWORD now)
{
    if (s == NULL || idx < 0 || idx >= s->off_count) {
        return;
    }
    unsigned char cnt = s->skill_fail_cnt[idx];
    if (cnt < 10) cnt++;
    s->skill_fail_cnt[idx] = cnt;
    DWORD backoff = (cnt >= 3) ? 120000u : ((cnt == 2) ? 25000u : 8000u);
    s->skill_fail_until[idx] = now + backoff;
}

static void uap_mark_skill_succeeded(uap_slot_t *s, int idx, DWORD now)
{
    if (s == NULL) {
        return;
    }
    s->want_cast = 0;
    s->want_cast_since = 0;
    s->desired_skill_id = 0;
    s->last_skill_tick = now;
    s->last_cmd_sid = 0;
    s->last_cmd_idx = -1;
    s->move_dir_x = 0;
    s->move_dir_y = 0;
    s->stuck_since_tick = 0;
    s->progress_since_tick = 0;
    s->progress_best_dist = 0;
    s->avoid_until_tick = 0;
    uap_clear_keys(s);
    if (idx >= 0 && idx < s->off_count) {
        s->skill_fail_cnt[idx] = 0;
        s->skill_fail_until[idx] = 0;
        s->skill_cast_cd_until[idx] = now + 3800u;
        s->next_skill_cursor = (idx + 1) % s->off_count;
        s->last_fired_sid = s->off_skills[idx];
    }
}

static void *__fastcall hook_uap_get_sm(void *ch)
{
    if (g_uap_in_dungeon && ch != NULL) {
        int idx = uap_find_slot_by_ch(ch);
        if (idx >= 0) {
            uap_slot_t *s = &g_uap_slots[idx];
            if (s->fake_sm == NULL) {
                uap_ensure_fake_sm(s);
            }
            if (s->fake_sm != NULL) {
                return s->fake_sm;
            }
        }
    }
    return g_uap_orig_get_sm(ch);
}

typedef struct {
    int is_ranged;    /* 0=melee, 1=mid/hybrid, 2=ranged */
    int ideal_x;      /* preferred standing X offset from target */
    int skill_max_x;  /* max X dist to fire subclass/awakening skill */
    int skill_max_y;  /* max Y dist to fire subclass/awakening skill */
    int base_max_x;   /* max X dist to fire base skill */
    int base_max_y;   /* max Y dist to fire base skill */
    int atk_max_x;    /* max X dist to fire basic attack */
    int atk_max_y;    /* max Y dist to fire basic attack */
    int stop_x;       /* steer stop_x hysteresis */
    int start_x;      /* steer start_x hysteresis */
} uap_combat_profile_t;

static uap_combat_profile_t uap_get_combat_profile(int job, int growtype)
{
    /* Long-range casters/gunners/archers */
    int is_long =
        (job == 2) ||
        (job == 5) ||
        (job == 3 && growtype != 3) ||
        (job == 8 && growtype != 3 && growtype != 4) ||
        (job == 10) ||
        (job == 16);
    if (is_long) {
        uap_combat_profile_t p = { 2, 180, 305, 54, 225, 44, 190, 36, 32, 54 };
        if ((job == 2 || job == 5) && growtype == 1) {
            /* Ranger: slightly closer sweet spot */
            p.ideal_x = 150;
            p.skill_max_x = 270;
            p.skill_max_y = 50;
        }
        return p;
    }
    /* Mid-range / hybrid classes */
    int is_mid =
        (job == 0 && (growtype == 2 || growtype == 4)) ||
        ((job == 1 || job == 7) && growtype == 1) ||
        (job == 4 && (growtype == 1 || growtype == 3)) ||
        (job == 6 && (growtype == 2 || growtype == 3)) ||
        (job == 8 && growtype == 3) ||
        (job == 11 && (growtype == 2 || growtype == 3)) ||
        (job == 12 && growtype == 2) ||
        (job == 13 && (growtype == 3 || growtype == 4)) ||
        (job == 14 && (growtype == 1 || growtype == 3)) ||
        (job == 15 && (growtype == 1 || growtype == 4));
    if (is_mid) {
        uap_combat_profile_t p = { 1, 112, 240, 48, 175, 40, 128, 34, 24, 42 };
        return p;
    }
    /* Pure melee classes (Slayer, Fighter, Thief, Battle Mage, Swift Master, Dark Knight, etc.) */
    {
        uap_combat_profile_t p = { 0, 72, 190, 44, 135, 36, 100, 30, 18, 32 };
        return p;
    }
}

static volatile LONG g_pvp_diag_cmd_calls = 0;
static volatile LONG g_pvp_diag_cmd_match_logs = 0;
static volatile LONG g_pvp_diag_use_logs = 0;
static volatile LONG g_pvp_diag_tick_logs = 0;
static volatile LONG g_pvp_diag_town_logs = 0;
static DWORD g_pvp_diag_last_tick = 0;
static DWORD g_pvp_diag_town_tick = 0;
static int g_pvp_diag_last_scene = -1;

static int __fastcall hook_uap_sm_check_cmd(void *sm, int skill_id, void *out_keys, unsigned char a4, unsigned char a5)
{
    if (g_uap_in_dungeon && sm != NULL) {
        int sidx = uap_find_slot_by_fake_sm(sm);
        if (sidx >= 0) {
            uap_slot_t *s = &g_uap_slots[sidx];
            DWORD now = GetTickCount();
            if (s->ch == NULL) {
                return -1;
            }
            // Priority 1: Quick Rebound (46 / 190) when knocked down
            if (s->want_qr && (skill_id == UAP_SKILL_QUICK_REBOUND || skill_id == 190)) {
                s->want_qr = 0;
                s->last_qr_tick = now;
                s->qr_hold_until = now + 900u;
                return 0;
            }
            // Priority 2: Native Backstep dodge (169)
            if (s->want_backstep && skill_id == UAP_SKILL_BACKSTEP) {
                int fdir = s->backstep_face_dir;
                s->want_backstep = 0;
                s->backstep_cd_until = now + 2600u;
                s->want_cast = 0;
                s->want_cast_since = 0;
                __try {
                    void **vt = *(void ***)s->ch;
                    ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(s->ch, fdir);
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    return -1;
                }
                if (InterlockedIncrement(&g_uap_dodge_logs) <= 24) {
                    uap_log("uap: backstep pslot=%d dir=%d\n", s->party_slot, fdir);
                }
                return fdir;
            }
            // Priority 3: Native Self/Party Buff Execution (CheckCommand -> UseSkill -> SetState)
            if (s->pending_buff_sid > 0 && skill_id == s->pending_buff_sid &&
                (int)(s->pending_buff_until - now) > 0) {
                int bdir = s->pending_cast_dir;
                __try {
                    void *ch = s->ch;
                    void **vt = *(void ***)ch;
                    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
                    uap_skill_get_lv_fn fn_get_lv = (uap_skill_get_lv_fn)(g_uap_exe + UAP_FN_SKILL_GET_LV_RVA);
                    uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
                    uap_skill_on_cd_fn fn_cd = (uap_skill_on_cd_fn)(g_uap_exe + UAP_FN_SKILL_IS_ON_CD_RVA);
                    uap_skill_is_cooltime_fn fn_cooltime = (uap_skill_is_cooltime_fn)(g_uap_exe + UAP_FN_SKILL_IS_COOLTIME_RVA);
                    void *sk = fn_get_sk(ch, skill_id, 1);
                    if (sk == NULL || ((BYTE *)sk)[0x1D5D] == 0) {
                        return -1;
                    }
                    if (fn_cooltime(sk, 0) != 0 || fn_cd(sk) != 0) {
                        return -1;
                    }
                    if (fn_get_lv(sk, 1) <= 0) {
                        int lv0 = fn_get_lv(sk, 0);
                        int fix_lv = (lv0 > 0) ? lv0 : 1;
                        fn_set(sk, 0, fix_lv);
                        fn_set(sk, 1, fix_lv);
                    }
                    ((uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA))(sk, 1);
                    ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, bdir);
                    s->last_cmd_sid = skill_id;
                    s->last_cmd_idx = -1;
                    s->last_cmd_tick = now;
                    if (s->log_budget > 0) {
                        s->log_budget--;
                        uap_log("uap: buff_cmd pslot=%d sid=%d dir=%d\n", s->party_slot, skill_id, bdir);
                    }
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    return -1;
                }
                return bdir;
            }
            if (!s->want_cast || (int)(s->pending_until_tick - now) <= 0) {
                return -1;
            }
            if (s->last_cmd_sid > 0 && (now - s->last_cmd_tick) < 120u) {
                return -1;
            }
            int k = uap_find_skill_idx(s, skill_id);
            if (k < 0) {
                return -1;
            }
            // Enforce prioritized skill rotation: strictly match desired_skill_id for
            // the first 65ms, then prefer subclass/awakening skills up to 130ms, and
            // fall back to any ready offensive skill after 130ms to prevent stalls.
            DWORD wait_ms = now - s->want_cast_since;
            if (s->desired_skill_id > 0 && wait_ms < 65u && skill_id != s->desired_skill_id) {
                return -1;
            }
            if (s->desired_skill_id > 0 && wait_ms >= 65u && wait_ms < 130u &&
                s->sub_skill_count > 0 && k >= s->sub_skill_count) {
                return -1;
            }
            if (skill_id == s->last_fired_sid && s->off_count > 1 && (now - s->last_skill_tick) < 3800u) {
                return -1;
            }
            if (s->skill_fail_until[k] != 0 && (int)(s->skill_fail_until[k] - now) > 0) {
                return -1;
            }
            if (s->skill_cast_cd_until[k] != 0 && (int)(s->skill_cast_cd_until[k] - now) > 0) {
                return -1;
            }
            uap_combat_profile_t prof = uap_get_combat_profile(s->job, s->growtype);
            int max_x = (k < s->sub_skill_count) ? prof.skill_max_x : prof.base_max_x;
            int max_y = (k < s->sub_skill_count) ? prof.skill_max_y : prof.base_max_y;
            if (s->pending_adx > max_x || s->pending_ady > max_y) {
                return -1;
            }
            int dir = -1;
            __try {
                void *ch = s->ch;
                void **vt = *(void ***)ch;
                int live_dir = s->pending_cast_dir;
                int live_adx = s->pending_adx;
                int live_ady = s->pending_ady;
                if (s->target != NULL) {
                    void **tvt = *(void ***)s->target;
                    UINT32 tmask = *(UINT32 *)((BYTE *)s->target + 0x1AC);
                    int is_pillar = ((tmask & 0x200u) == 0 && (tmask & 0x21u) == 0x21u);
                    int is_valid_tmask = ((tmask & 0x211u) == 0x211u || (tmask & 0x111u) == 0x111u || is_pillar);
                    if (!is_valid_tmask ||
                        (!is_pillar && ((uap_vtbl_is_dead_fn)tvt[0x0990 / sizeof(void *)])(s->target)) ||
                        ((uap_vtbl_get_hp_fn)tvt[0x0AF0 / sizeof(void *)])(s->target) <= 0 ||
                        (!is_pillar && ((uap_vtbl_bool_fn)tvt[0x09A0 / sizeof(void *)])(s->target))) {
                        s->want_cast = 0;
                        s->want_cast_since = 0;
                        return -1;
                    }
                    uap_obj_get_pos_fn fn_px = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_X_RVA);
                    uap_obj_get_pos_fn fn_py = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_Y_RVA);
                    int cur_ax = fn_px(ch);
                    int cur_ay = fn_py(ch);
                    int tx = fn_px(s->target);
                    int ty = fn_py(s->target);
                    int tz = ((uap_vtbl_get_int_fn)tvt[0x01E0 / sizeof(void *)])(s->target);
                    if (tz > 125 || tz < -40) {
                        return -1;
                    }
                    int ldx = tx - cur_ax;
                    int ldy = ty - cur_ay;
                    live_adx = (ldx < 0) ? -ldx : ldx;
                    live_ady = (ldy < 0) ? -ldy : ldy;
                    if (live_adx > max_x + 16 || live_ady > max_y + 8) {
                        return -1;
                    }
                    if (live_adx >= 4) {
                        live_dir = (ldx >= 0) ? 1 : 0;
                    }
                }
                uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
                uap_skill_get_lv_fn fn_get_lv = (uap_skill_get_lv_fn)(g_uap_exe + UAP_FN_SKILL_GET_LV_RVA);
                uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
                uap_skill_on_cd_fn fn_cd = (uap_skill_on_cd_fn)(g_uap_exe + UAP_FN_SKILL_IS_ON_CD_RVA);
                uap_skill_is_cooltime_fn fn_cooltime = (uap_skill_is_cooltime_fn)(g_uap_exe + UAP_FN_SKILL_IS_COOLTIME_RVA);
                void *sk = fn_get_sk(ch, skill_id, 1);
                if (sk == NULL || ((BYTE *)sk)[0x1D5D] == 0) {
                    return -1;
                }
                if (fn_cooltime(sk, 0) != 0 || fn_cd(sk) != 0) {
                    return -1;
                }
                if (fn_get_lv(sk, 1) <= 0) {
                    int lv0 = fn_get_lv(sk, 0);
                    int fix_lv = (lv0 > 0) ? lv0 : 1;
                    fn_set(sk, 0, fix_lv);
                    fn_set(sk, 1, fix_lv);
                }
                ((uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA))(sk, 1);
                ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, live_dir);
                dir = live_dir;
                s->last_cmd_sid = skill_id;
                s->last_cmd_idx = k;
                s->last_cmd_tick = now;
                if (s->log_budget > 0) {
                    s->log_budget--;
                    uap_log("uap: cmd_fire pslot=%d sid=%d dir=%d dist=(%d,%d)\n",
                            s->party_slot, skill_id, dir, live_adx, live_ady);
                }
            } __except (EXCEPTION_EXECUTE_HANDLER) {
                return -1;
            }
            return dir;
        }
    }
    int ret = g_uap_orig_sm_check_cmd(sm, skill_id, out_keys, a4, a5);
    if (g_uap_exe != NULL && uap_get_scene_type() == 4) {
        InterlockedIncrement(&g_pvp_diag_cmd_calls);
        if (ret >= 0 && InterlockedIncrement(&g_pvp_diag_cmd_match_logs) <= 24) {
            uap_log("pvp-diag: CheckSkillCommand MATCH sm=%p sid=%d a4=%u a5=%u -> ret=%d\n",
                    sm, skill_id, (unsigned)a4, (unsigned)a5, ret);
        }
    }
    return ret;
}

static unsigned char __fastcall hook_uap_use_skill(void *ch, int skill_id, unsigned char a3, unsigned char a4, unsigned char a5, int a6, unsigned char a7, unsigned char a8, unsigned char a9)
{
    if (g_uap_in_dungeon && ch != NULL) {
        int sidx = uap_find_slot_by_ch(ch);
        if (sidx >= 0) {
            uap_slot_t *s = &g_uap_slots[sidx];
            DWORD now = GetTickCount();
            unsigned char ok = g_uap_orig_use_skill(ch, skill_id, 0, 0, 0, a6, a7, a8, a9);
            int k = uap_find_skill_idx(s, skill_id);
            int bidx = uap_is_buff_sid(s, skill_id);
            if (ok != 0) {
                s->busy_last_sid = skill_id;
                s->busy_last_idx = k;
                uap_mark_skill_succeeded(s, k, now);
                if (bidx >= 0) {
                    s->buffs[bidx].next_try_tick = now + s->buffs[bidx].refresh_ms;
                    s->buffs[bidx].fail_cnt = 0;
                    s->pending_buff_sid = 0;
                    s->pending_buff_idx = -1;
                    s->pending_buff_until = 0;
                    s->buff_global_cd_until = now + 700u;
                    if (s->log_budget > 0) {
                        s->log_budget--;
                        uap_log("uap: buff_ok pslot=%d ch=%p sid=%d party=%d\n",
                                s->party_slot, ch, skill_id,
                                (s->buffs[bidx].flags & UAP_BUFF_FLAG_PARTY) ? 1 : 0);
                    }
                } else if (skill_id != UAP_SKILL_BACKSTEP &&
                           skill_id != UAP_SKILL_QUICK_REBOUND &&
                           skill_id != 190) {
                    s->skill_burst_rem--;
                    if (s->skill_burst_rem <= 0 && s->job != 10) {
                        s->combat_mode = UAP_COMBAT_ATK_WEAVE;
                        s->atk_weave_until = now + 700u;
                        s->next_skill_ready_tick = now + 950u;
                    } else {
                        s->next_skill_ready_tick = now + 800u;
                    }
                }
                if (bidx < 0 && s->log_budget > 0) {
                    s->log_budget--;
                    uap_log("uap: cast_ok pslot=%d ch=%p sid=%d\n", s->party_slot, ch, skill_id);
                }
            } else {
                if (bidx >= 0) {
                    if (s->buffs[bidx].fail_cnt < 5) s->buffs[bidx].fail_cnt++;
                    s->buffs[bidx].next_try_tick = now + ((s->buffs[bidx].fail_cnt >= 2) ? 45000u : 15000u);
                    if (s->pending_buff_sid == skill_id) {
                        s->pending_buff_sid = 0;
                        s->pending_buff_idx = -1;
                        s->pending_buff_until = 0;
                    }
                } else {
                    uap_mark_skill_failed(s, k, now);
                }
                if (s->last_cmd_sid == skill_id) {
                    s->last_cmd_sid = 0;
                    s->last_cmd_idx = -1;
                }
                if (InterlockedIncrement(&g_uap_cmd_diag_logs) <= 12) {
                    uap_log("uap: cast_fail pslot=%d sid=%d\n", s->party_slot, skill_id);
                }
            }
            return ok;
        }
    }
    unsigned char ok = g_uap_orig_use_skill(ch, skill_id, a3, a4, a5, a6, a7, a8, a9);
    if (g_uap_exe != NULL && ch != NULL && uap_get_scene_type() == 4) {
        __try {
            void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
            if (ch == lp && InterlockedIncrement(&g_pvp_diag_use_logs) <= 32) {
                uap_log("pvp-diag: UseSkill sid=%d a3=%u a4=%u a5=%u a6=%d a7=%u a8=%u a9=%u -> ok=%u\n",
                        skill_id, (unsigned)a3, (unsigned)a4, (unsigned)a5, a6,
                        (unsigned)a7, (unsigned)a8, (unsigned)a9, (unsigned)ok);
            }
        } __except (EXCEPTION_EXECUTE_HANDLER) {
        }
    }
    return ok;
}

static void uap_pre_sync_dungeon_party(void *stage, void *cur_map)
{
    __try {
        void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
        void *local_pm = uap_get_local_pm();
        void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
        if (party == NULL || local_pm == NULL) {
            return;
        }
        uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
        uap_pm_get_charac_fn fn_ch = (uap_pm_get_charac_fn)(g_uap_exe + UAP_FN_PM_GET_CHARAC_RVA);
        int active_count = 0;
        for (int pslot = 0; pslot < 4 && active_count < UAP_MAX_SLOTS; pslot++) {
            void *pm = fn_get(party, pslot);
            if (pm == NULL || pm == local_pm) {
                continue;
            }
            if (!uap_pm_is_ai(pm)) {
                continue;
            }
            void *ch = fn_ch(pm);
            if (ch == NULL || ch == lp) {
                continue;
            }
            uap_slot_t *s = &g_uap_slots[active_count];
            if (s->ch != ch) {
                s->skills_ready = 0;
                s->cinput = NULL;
            }
            s->active = 1;
            s->party_slot = pslot;
            s->pm = pm;
            s->ch = ch;
            s->stage = stage;
            s->cur_map = cur_map;
            ((BYTE *)ch)[0x13F63] = 1;
            ((BYTE *)ch)[0x13F64] = 1;
            ((BYTE *)ch)[0x16C78] = 0;
            uap_ensure_private_cinput(s, ch, lp);
            active_count++;
        }
        for (int k = active_count; k < UAP_MAX_SLOTS; k++) {
            g_uap_slots[k].active = 0;
            g_uap_slots[k].ch = NULL;
            uap_clear_keys(&g_uap_slots[k]);
        }
        if (active_count > 0) {
            InterlockedExchange(&g_uap_in_dungeon, 1);
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        uap_log("uap: pre_sync_dungeon_party SEH exception\n");
    }
}

static void uap_revive_ai(uap_slot_t *s, void *ch, DWORD now);

static void uap_sync_dungeon_party(void *stage, void *cur_map, int is_new_run)
{
    if (cur_map != g_uap_guard_map) {
        uap_reset_softlock_guard();
        g_uap_guard_map = cur_map;
    }
    __try {
        void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
        void *local_pm = uap_get_local_pm();
        void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
        if (party == NULL || local_pm == NULL) {
            return;
        }
        uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
        uap_pm_get_charac_fn fn_ch = (uap_pm_get_charac_fn)(g_uap_exe + UAP_FN_PM_GET_CHARAC_RVA);
        int my_slot = ((uap_party_my_slot_fn)(g_uap_exe + UAP_FN_PARTY_MY_SLOT_RVA))(party);

        int active_count = 0;
        for (int pslot = 0; pslot < 4 && active_count < UAP_MAX_SLOTS; pslot++) {
            void *pm = fn_get(party, pslot);
            if (pm == NULL || pm == local_pm) {
                continue;
            }
            if (!uap_pm_is_ai(pm)) {
                uap_log("uap: skip human pslot=%d aid=%u\n", pslot, (unsigned)uap_pm_actor_id(pm));
                continue;
            }
            void *ch = fn_ch(pm);
            if (ch == NULL || ch == lp) {
                continue;
            }
            uap_slot_t *s = &g_uap_slots[active_count];
            int need_init = (!s->active || s->ch != ch || !s->skills_ready || s->off_count == 0);
            void **vt = *(void ***)ch;
            s->active = 1;
            s->party_slot = pslot;
            s->pm = pm;
            s->ch = ch;
            s->stage = stage;
            s->cur_map = cur_map;
            s->job = ((uap_vtbl_get_state_fn)vt[0x10B8 / sizeof(void *)])(ch);
            s->growtype = ((uap_vtbl_get_state_fn)vt[0x10C8 / sizeof(void *)])(ch);
            s->second_grow = *(int *)((BYTE *)ch + 0x6FB8);
            s->level = uap_decrypt_read((const BYTE *)pm + 0xD8 + 0x18);
            if (s->level <= 0 || s->level > 200) {
                s->level = 50;
            }
            s->target = NULL;
            s->target_lock_until = 0;
            s->move_dir_x = 0;
            s->move_dir_y = 0;
            s->last_pos_x = 0;
            s->last_pos_y = 0;
            s->progress_best_dist = 0;
            s->progress_since_tick = 0;
            s->stuck_since_tick = 0;
            s->avoid_until_tick = 0;
            s->avoid_dir_x = 0;
            s->avoid_dir_y = 0;
            s->atk_state_since = 0;
            s->tick_log_budget = 8;
            s->log_budget = 12;
            s->sk_diag_logged = 0;

            ((BYTE *)ch)[0x13F63] = 1;
            ((BYTE *)ch)[0x13F64] = 1;
            ((BYTE *)ch)[0x16C78] = 0;
            uap_ensure_private_cinput(s, ch, lp);
            uap_ensure_fake_sm(s);
            uap_sync_phases(ch, lp);
            ((BYTE *)party)[0x218 + pslot] = 0;
            *(int *)((BYTE *)party + 0x220 + pslot * 4) = 0;

            // Belt-and-suspenders sync for CParty scene/map barrier table (matches 0x143F1BA90).
            if (my_slot >= 0 && my_slot < 8) {
                int sc = *(int *)((BYTE *)party + my_slot * 8 + 0x240);
                int mp = *(int *)((BYTE *)party + my_slot * 8 + 0x244);
                if (sc != 0) {
                    *(int *)((BYTE *)party + pslot * 8 + 0x240) = sc;
                    *(int *)((BYTE *)party + pslot * 8 + 0x244) = mp;
                    *(int *)((BYTE *)party + 0x2A0) = 0;
                }
            }

            if (need_init || is_new_run) {
                memset(s->skill_fail_until, 0, sizeof(s->skill_fail_until));
                memset(s->skill_cast_cd_until, 0, sizeof(s->skill_cast_cd_until));
                memset(s->skill_fail_cnt, 0, sizeof(s->skill_fail_cnt));
                for (int b = 0; b < s->buff_count; b++) {
                    s->buffs[b].next_try_tick = 0;
                    s->buffs[b].fail_cnt = 0;
                }
                s->pending_buff_sid = 0;
                s->pending_buff_idx = -1;
                s->pending_buff_until = 0;
                s->buff_global_cd_until = 0;
                s->want_cast = 0;
                s->want_cast_since = 0;
                s->desired_skill_id = 0;
                s->dead_since_tick = 0;
                s->lp_in_door_since = 0;
                s->next_buff_try_tick = 0;
                s->next_skill_ready_tick = 0;
                s->last_cmd_sid = 0;
                s->last_cmd_idx = -1;
                s->busy_state = 0;
                s->busy_last_sid = 0;
                s->busy_last_idx = -1;
            }
            if (need_init) {
                uap_scale_and_collect_skills(s, ch);
                ((uap_vtbl_rebuild_fn)vt[0x1BB0 / sizeof(void *)])(ch, 1);
                // Ensure tab 1 levels survived RebuildStats for actives, passives, buffs, and utilities.
                int lv1_ok = 0;
                {
                    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
                    uap_skill_get_lv_fn fn_get_lv = (uap_skill_get_lv_fn)(g_uap_exe + UAP_FN_SKILL_GET_LV_RVA);
                    uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
                    uap_skill_set_1b88_fn fn_set_1b88 = (uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA);
                    for (int k = 0; k < s->off_count; k++) {
                        void *sk = fn_get_sk(ch, s->off_skills[k], 1);
                        if (sk != NULL) {
                            if (fn_get_lv(sk, 1) <= 0) {
                                int lv0 = fn_get_lv(sk, 0);
                                fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                            }
                            if (fn_get_lv(sk, 1) > 0) {
                                lv1_ok++;
                            }
                        }
                    }
                    int restored_passives = 0;
                    for (int k = 0; k < s->passive_count; k++) {
                        void *sk = fn_get_sk(ch, s->passive_skills[k], 1);
                        if (sk != NULL && fn_get_lv(sk, 1) <= 0) {
                            int lv0 = fn_get_lv(sk, 0);
                            if (lv0 > 0) {
                                fn_set(sk, 1, lv0);
                                restored_passives++;
                            }
                        }
                    }
                    for (int b = 0; b < s->buff_count; b++) {
                        void *sk = fn_get_sk(ch, s->buffs[b].skill_id, 1);
                        if (sk != NULL) {
                            if (fn_get_lv(sk, 1) <= 0) {
                                int lv0 = fn_get_lv(sk, 0);
                                fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                            }
                            fn_set_1b88(sk, 1);
                        }
                    }
                    int extras[3] = { UAP_SKILL_QUICK_REBOUND, 190, UAP_SKILL_BACKSTEP };
                    for (int e = 0; e < 3; e++) {
                        if (extras[e] <= 0) continue;
                        void *sk = fn_get_sk(ch, extras[e], 1);
                        if (sk != NULL && fn_get_lv(sk, 1) <= 0) {
                            int lv0 = fn_get_lv(sk, 0);
                            fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                        }
                    }
                    if (restored_passives > 0) {
                        // Re-run RebuildStats once restored tab-1 passives are populated so
                        // Armor/Weapon Mastery, Crit, and subclass passives apply to live dungeon stats.
                        ((uap_vtbl_rebuild_fn)vt[0x1BB0 / sizeof(void *)])(ch, 1);
                        for (int k = 0; k < s->off_count; k++) {
                            void *sk = fn_get_sk(ch, s->off_skills[k], 1);
                            if (sk != NULL && fn_get_lv(sk, 1) <= 0) {
                                int lv0 = fn_get_lv(sk, 0);
                                fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                            }
                        }
                        for (int k = 0; k < s->passive_count; k++) {
                            void *sk = fn_get_sk(ch, s->passive_skills[k], 1);
                            if (sk != NULL && fn_get_lv(sk, 1) <= 0) {
                                int lv0 = fn_get_lv(sk, 0);
                                if (lv0 > 0) fn_set(sk, 1, lv0);
                            }
                        }
                        for (int b = 0; b < s->buff_count; b++) {
                            void *sk = fn_get_sk(ch, s->buffs[b].skill_id, 1);
                            if (sk != NULL) {
                                if (fn_get_lv(sk, 1) <= 0) {
                                    int lv0 = fn_get_lv(sk, 0);
                                    fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                                }
                                fn_set_1b88(sk, 1);
                            }
                        }
                        for (int e = 0; e < 3; e++) {
                            if (extras[e] <= 0) continue;
                            void *sk = fn_get_sk(ch, extras[e], 1);
                            if (sk != NULL && fn_get_lv(sk, 1) <= 0) {
                                int lv0 = fn_get_lv(sk, 0);
                                fn_set(sk, 1, (lv0 > 0) ? lv0 : 1);
                            }
                        }
                    }
                }
                __int64 max_hp = ((uap_vtbl_get_hp_fn)vt[0x0AF8 / sizeof(void *)])(ch);
                if (max_hp > 0) {
                    ((uap_vtbl_set_hp_fn)vt[0x0AE8 / sizeof(void *)])(ch, max_hp, 0, 1);
                }
                int max_mp = ((uap_vtbl_get_mp_fn)vt[0x0B08 / sizeof(void *)])(ch);
                if (max_mp > 0) {
                    ((uap_vtbl_set_mp_fn)vt[0x12B8 / sizeof(void *)])(ch, max_mp, 1);
                }
                s->log_budget = 8;
                uap_log("uap: init slot=%d pslot=%d ch=%p job=%d grow=%d sec=%d lv=%d hp=%lld mp=%d skills=%d(sub=%d,pas=%d,lv1=%d) buffs=%d([%d,%d,%d,%d]) first=[%d,%d,%d,%d,%d,%d] inp=%p\n",
                        active_count, pslot, ch, s->job, s->growtype, s->second_grow, s->level, (long long)max_hp, max_mp,
                        s->off_count, s->sub_skill_count, s->passive_count, lv1_ok,
                        s->buff_count,
                        s->buff_count > 0 ? s->buffs[0].skill_id : 0,
                        s->buff_count > 1 ? s->buffs[1].skill_id : 0,
                        s->buff_count > 2 ? s->buffs[2].skill_id : 0,
                        s->buff_count > 3 ? s->buffs[3].skill_id : 0,
                        s->off_count > 0 ? s->off_skills[0] : 0,
                        s->off_count > 1 ? s->off_skills[1] : 0,
                        s->off_count > 2 ? s->off_skills[2] : 0,
                        s->off_count > 3 ? s->off_skills[3] : 0,
                        s->off_count > 4 ? s->off_skills[4] : 0,
                        s->off_count > 5 ? s->off_skills[5] : 0,
                        s->cinput);
            } else if (is_new_run) {
                uap_revive_ai(s, ch, GetTickCount());
            }
            uap_ensure_walk_enabled(ch);
            active_count++;
        }
        for (int k = active_count; k < UAP_MAX_SLOTS; k++) {
            g_uap_slots[k].active = 0;
            g_uap_slots[k].ch = NULL;
            uap_clear_keys(&g_uap_slots[k]);
        }
        InterlockedExchange(&g_uap_in_dungeon, active_count > 0 ? 1 : 0);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        uap_log("uap: sync_dungeon_party SEH exception\n");
    }
}

static void __fastcall hook_uap_add_party_users(void *stage, void *users_vec, void *prev_map, void *cur_map, void *arg5, int x, int y)
{
    uap_pre_sync_dungeon_party(stage, cur_map);
    g_uap_orig_add_party_users(stage, users_vec, prev_map, cur_map, arg5, x, y);
    uap_sync_dungeon_party(stage, cur_map, prev_map == NULL ? 1 : 0);
}

static int uap_try_queue_skill(void *ch, int skill_id, int allow_down,
                               int *c_null, int *c_d5d, int *c_unuse, int *c_execfail)
{
    if (ch == NULL || skill_id <= 0) {
        if (c_null != NULL) (*c_null)++;
        return 0;
    }
    void **vt = *(void ***)ch;
    void *sm = ((uap_vtbl_get_ptr_fn)vt[0x2068 / sizeof(void *)])(ch);
    uap_sm_get_skill_fn fn_get = (uap_sm_get_skill_fn)(g_uap_exe + UAP_FN_SM_GET_SKILL_RVA);
    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
    uap_skill_get_lv_fn fn_get_lv = (uap_skill_get_lv_fn)(g_uap_exe + UAP_FN_SKILL_GET_LV_RVA);
    uap_skill_set_lv_fn fn_set = (uap_skill_set_lv_fn)(g_uap_exe + UAP_FN_SKILL_SET_LV_RVA);
    uap_skill_enc_id_fn fn_eid = (uap_skill_enc_id_fn)(g_uap_exe + UAP_FN_SKILL_ENC_ID_RVA);
    uap_skill_on_cd_fn  fn_cd  = (uap_skill_on_cd_fn)(g_uap_exe + UAP_FN_SKILL_IS_ON_CD_RVA);
    uap_skill_is_cooltime_fn fn_cooltime = (uap_skill_is_cooltime_fn)(g_uap_exe + UAP_FN_SKILL_IS_COOLTIME_RVA);
    uap_vtbl_use_skill_fn fn_use_sk = (uap_vtbl_use_skill_fn)vt[0x1EF0 / sizeof(void *)];

    ((BYTE *)ch)[0x13F63] = 1;
    ((BYTE *)ch)[0x13F64] = 1;
    ((BYTE *)ch)[0x17158] = 0;
    ((BYTE *)ch)[0x1715A] = 0;
    ((BYTE *)ch)[0x16C78] = 0;

    void *sk = fn_get_sk(ch, skill_id, 1);
    if (sk == NULL && sm != NULL) {
        sk = fn_get(sm, skill_id);
    }
    if (sk == NULL) {
        if (c_null != NULL) (*c_null)++;
        return 0;
    }
    if (((BYTE *)sk)[0x1D5D] == 0) {
        if (c_d5d != NULL) (*c_d5d)++;
        return 0;
    }
    if (fn_cooltime(sk, 0) != 0 || fn_cd(sk) != 0) {
        if (c_unuse != NULL) (*c_unuse)++;
        return 0;
    }
    if (fn_get_lv(sk, 1) <= 0) {
        int lv0 = fn_get_lv(sk, 0);
        int fix_lv = (lv0 > 0) ? lv0 : 1;
        fn_set(sk, 0, fix_lv);
        fn_set(sk, 1, fix_lv);
    }
    if (!allow_down) {
        ((uap_skill_set_1b88_fn)(g_uap_exe + UAP_FN_SKILL_SET_1B88_RVA))(sk, 1);
    }
    // Skip CSkill::IsUsable (0x143EE8790): it checks the local player's global Clear Cube
    // inventory (0x143EE8B85) instead of the AI's; UseSkill(..., arg5=0) is authoritative.
    const BYTE *enc = fn_eid(sk);
    int eff_id = (enc != NULL) ? uap_decrypt_read(enc) : skill_id;
    if (eff_id <= 0 || eff_id >= 10000) {
        eff_id = skill_id;
    }
    // Execute directly via CUserCharac::UseSkill (vtable+0x1EF0 = 0x143D69690).
    // arg3=0 silences system chat notices (cooldown/MP/cube/uses) for AI teammates;
    // arg4=0 skips MP/cube cost check (0x143D69F85); arg5=0 skips Clear Cube / item
    // inventory check (0x143D6A3E0 -> 0x143D6A875) for AI with empty inventory.
    unsigned char ok = fn_use_sk(ch, eff_id, 0, 0, 0, -1, 0, 0, 1);
    if (ok == 0) {
        if (c_execfail != NULL) (*c_execfail)++;
        return 0;
    }
    return 1;
}

// Standing X basic attack matching DFO.exe 0x143D31AAC..0x143D31B6D:
// STATE_ATTACK = 8 with a 1-element std::vector<int>{0}.
static void uap_start_standing_attack(void *ch)
{
    uap_vec_int_t vec;
    int hit = 0;
    ((uap_vec_init_fn)(g_uap_exe + UAP_FN_VEC_INT_INIT_RVA))(&vec);
    ((uap_vec_emplace_fn)(g_uap_exe + UAP_FN_VEC_INT_EMPLACE_RVA))(&vec, vec.last, &hit);
    void **vt = *(void ***)ch;
    ((uap_vtbl_set_state_fn)vt[0x0C30 / sizeof(void *)])(ch, UAP_STATE_ATTACK, &vec, 1, 0, NULL, 1, 0, 1);
    ((uap_vec_clear_fn)(g_uap_exe + UAP_FN_VEC_INT_CLEAR_RVA))(&vec);
    if (vec.proxy != NULL) {
        ((uap_game_free_fn)(g_uap_exe + UAP_FN_GAME_FREE_RVA))(vec.proxy, 0x10);
    }
}

static void uap_force_stand_state(void *ch, uap_slot_t *s)
{
    if (ch == NULL || s == NULL) {
        return;
    }
    __try {
        void **vt = *(void ***)ch;
        ((uap_vtbl_set_int_fn)vt[0x0C38 / sizeof(void *)])(ch, UAP_STATE_STAND);
        uap_ensure_walk_enabled(ch);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
    s->want_cast = 0;
    s->want_cast_since = 0;
    s->want_backstep = 0;
    s->pending_buff_sid = 0;
    s->pending_buff_idx = -1;
    s->pending_buff_until = 0;
    s->busy_state = 0;
    s->busy_state_since = 0;
    s->busy_last_sid = 0;
    s->busy_last_idx = -1;
    s->move_dir_x = 0;
    s->move_dir_y = 0;
    s->desired_skill_id = 0;
    uap_clear_keys(s);
}

static void uap_revive_ai(uap_slot_t *s, void *ch, DWORD now)
{
    if (s == NULL || ch == NULL) {
        return;
    }
    __try {
        // Clear ProtectedInt32 dead flag at [ch + 0x5810] (verified 0x143c4af90 / 0x144f1f2a0):
        // enc = (0 + 4) ^ 0x1F2A025C = 0x1F2A0258, chk = enc + 0 + 0xC4 = 0x1F2A031C.
        *(UINT32 *)((BYTE *)ch + 0x5810) = 0x1F2A0258u;
        *(UINT32 *)((BYTE *)ch + 0x5814) = 0x1F2A031Cu;
        void **vt = *(void ***)ch;
        __int64 max_hp = ((uap_vtbl_get_hp_fn)vt[0x0AF8 / sizeof(void *)])(ch);
        if (max_hp > 0) {
            ((uap_vtbl_set_hp_fn)vt[0x0AE8 / sizeof(void *)])(ch, max_hp, 0, 1);
            s->last_hp = max_hp;
        }
        int max_mp = ((uap_vtbl_get_mp_fn)vt[0x0B08 / sizeof(void *)])(ch);
        if (max_mp > 0) {
            ((uap_vtbl_set_mp_fn)vt[0x12B8 / sizeof(void *)])(ch, max_mp, 1);
        }
        uap_force_stand_state(ch, s);
        s->dead_since_tick = 0;
        s->next_buff_try_tick = 0;
        s->buff_global_cd_until = 0;
        s->pending_buff_sid = 0;
        s->pending_buff_idx = -1;
        s->pending_buff_until = 0;
        for (int b = 0; b < s->buff_count; b++) {
            s->buffs[b].next_try_tick = 0;
            s->buffs[b].fail_cnt = 0;
        }
        s->desired_skill_id = 0;
        s->dodge_until_tick = 0;
        uap_log("uap: auto_revive pslot=%d ch=%p hp=%lld tick=%lu\n", s->party_slot, ch, (long long)max_hp, (unsigned long)now);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

typedef struct {
    void    *obj;
    int      x;
    int      y;
    int      z;
    __int64  hp;
    __int64  max_hp;
    int      tier;
    int      state;
    int      dir;
    int      invinc;
    int      unhittable;
    int      is_pillar;
    int      cluster_cnt;
    int      cluster_cx;
    int      cluster_cy;
} uap_enemy_info_t;

static int uap_iabs(int v)
{
    return (v < 0) ? -v : v;
}

static int uap_fix_anim_speed(void *anim, float min_speed, float target_speed)
{
    if (anim == NULL || g_uap_exe == NULL) {
        return 0;
    }
    __try {
        uap_anim_get_speed_fn fn_get_spd = (uap_anim_get_speed_fn)(g_uap_exe + UAP_FN_ANIM_GET_SPEED_RVA);
        uap_anim_set_speed_fn fn_set_spd = (uap_anim_set_speed_fn)(g_uap_exe + UAP_FN_ANIM_SET_SPEED_RVA);
        float spd = fn_get_spd(anim);
        if ((spd > 0.0f && spd < min_speed) || (spd != spd)) {
            fn_set_spd(anim, target_speed);
            return 1;
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
    return 0;
}

static int uap_has_nearby_walkable(void *ch, int x, int y, int *out_x, int *out_y);

static void uap_softlock_guard(void *ch, void *lp, void *cur_map, void *list, int cnt, int lpx, int lpy, DWORD now)
{
    (void)lp;
    if (ch == NULL || list == NULL || cnt <= 0 || g_uap_exe == NULL) {
        return;
    }
    if (cur_map != g_uap_guard_map) {
        uap_reset_softlock_guard();
        g_uap_guard_map = cur_map;
    }
    if (g_uap_guard_last_scan != 0 && (now - g_uap_guard_last_scan) < 400u) {
        return;
    }
    g_uap_guard_last_scan = now;

    int any_ai_skill = 0;
    for (int k = 0; k < UAP_MAX_SLOTS; k++) {
        if (!g_uap_slots[k].active || g_uap_slots[k].ch == NULL) {
            continue;
        }
        __try {
            void *ach = g_uap_slots[k].ch;
            void **avt = *(void ***)ach;
            int st = ((uap_vtbl_get_state_fn)avt[0x0218 / sizeof(void *)])(ach);
            if (st != UAP_STATE_STAND && st != UAP_STATE_MOVE && st != UAP_STATE_ATTACK &&
                st != UAP_STATE_DAMAGE && st != UAP_STATE_DOWN && st != UAP_STATE_DIE) {
                any_ai_skill = 1;
                break;
            }
        } __except (EXCEPTION_EXECUTE_HANDLER) {
        }
    }
    if (any_ai_skill) {
        g_uap_guard_all_idle_since = 0;
    } else if (g_uap_guard_all_idle_since == 0) {
        g_uap_guard_all_idle_since = now;
    }
    DWORD all_idle_ms = (g_uap_guard_all_idle_since != 0) ? (now - g_uap_guard_all_idle_since) : 0;

    uap_obj_list_at_fn fn_at = (uap_obj_list_at_fn)(g_uap_exe + UAP_FN_OBJ_LIST_AT_RVA);
    uap_obj_is_enemy_fn fn_enemy = (uap_obj_is_enemy_fn)(g_uap_exe + UAP_FN_OBJ_IS_ENEMY_RVA);
    uap_obj_get_pos_fn fn_x = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_X_RVA);
    uap_obj_get_pos_fn fn_y = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_Y_RVA);
    uap_anim_is_end_fn fn_anim_end = (uap_anim_is_end_fn)(g_uap_exe + UAP_FN_ANIM_IS_END_RVA);
    uap_anim_set_flag_fn fn_anim_set_pause = (uap_anim_set_flag_fn)(g_uap_exe + UAP_FN_ANIM_SET_PAUSE_RVA);
    uap_anim_set_flag_fn fn_anim_set_flag6 = (uap_anim_set_flag_fn)(g_uap_exe + UAP_FN_ANIM_SET_FLAG6_RVA);

    BYTE po_seen[UAP_GUARD_MAX_TRACK];
    BYTE mon_seen[UAP_GUARD_MAX_TRACK];
    memset(po_seen, 0, sizeof(po_seen));
    memset(mon_seen, 0, sizeof(mon_seen));

    for (int i = 0; i < cnt; i++) {
        void *obj = NULL;
        __try {
            obj = fn_at(list, i);
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            obj = NULL;
        }
        if (obj == NULL || obj == lp) {
            continue;
        }

        __try {
            UINT32 tmask = *(UINT32 *)((BYTE *)obj + 0x1AC);
            void **ovt = *(void ***)obj;

            // Pass A: AI-owned CPassiveObject health & zombie cleanup.
            if ((tmask & 0x21u) == 0x21u && (tmask & 0x200u) == 0 && (tmask & 0x100u) == 0) {
                void *owner = ((uap_vtbl_get_ptr_fn)ovt[0x04F0 / sizeof(void *)])(obj);
                int owned_by_ai = 0;
                for (int k = 0; k < UAP_MAX_SLOTS; k++) {
                    if (g_uap_slots[k].active && g_uap_slots[k].ch != NULL && owner == g_uap_slots[k].ch) {
                        owned_by_ai = 1;
                        break;
                    }
                }
                if (!owned_by_ai) {
                    continue;
                }
                if (((BYTE *)obj)[0x360] == 0) {
                    continue;
                }
                UINT32 tpl = *(UINT32 *)((BYTE *)obj + 0x2400);
                void *po_anim = *(void **)((BYTE *)obj + 0x208);
                int po_ended = 0;
                if (po_anim != NULL) {
                    if (uap_fix_anim_speed(po_anim, 40.0f, 100.0f)) {
                        if (InterlockedIncrement(&g_uap_softlock_logs) <= 32) {
                            uap_log("uap: softlock_fix po_speed po=%p tpl=%u\n", obj, (unsigned)tpl);
                        }
                    }
                    po_ended = (int)fn_anim_end(po_anim);
                    if (((BYTE *)obj)[0x46A] != 0 && po_ended != 0) {
                        ((uap_vtbl_set_bool_fn)ovt[0x0140 / sizeof(void *)])(obj, 0);
                        if (InterlockedIncrement(&g_uap_softlock_logs) <= 32) {
                            uap_log("uap: softlock_fix po_zombie po=%p tpl=%u\n", obj, (unsigned)tpl);
                        }
                        continue;
                    }
                }
                int is_db_po = (tpl == 0x66E2u || tpl == 0x680322Bu);
                int has_atk_end = (*(void **)((BYTE *)obj + 0x870) != NULL && po_ended != 0);
                if (is_db_po || has_atk_end) {
                    int slot = -1;
                    int free_slot = -1;
                    for (int g = 0; g < UAP_GUARD_MAX_TRACK; g++) {
                        if (g_uap_po_guards[g].obj == obj) {
                            slot = g;
                            break;
                        }
                        if (free_slot < 0 && g_uap_po_guards[g].obj == NULL) {
                            free_slot = g;
                        }
                    }
                    if (slot < 0 && free_slot >= 0) {
                        slot = free_slot;
                        g_uap_po_guards[slot].obj = obj;
                        g_uap_po_guards[slot].first_seen = now;
                    }
                    if (slot >= 0) {
                        po_seen[slot] = 1;
                        DWORD age = now - g_uap_po_guards[slot].first_seen;
                        if ((is_db_po && age >= 7000u) || (has_atk_end && age >= 3000u)) {
                            ((uap_vtbl_set_bool_fn)ovt[0x0140 / sizeof(void *)])(obj, 0);
                            g_uap_po_guards[slot].obj = NULL;
                            g_uap_po_guards[slot].first_seen = 0;
                            po_seen[slot] = 0;
                            if (InterlockedIncrement(&g_uap_softlock_logs) <= 32) {
                                uap_log("uap: softlock_fix po_timeout po=%p tpl=0x%X age=%lu\n",
                                        obj, (unsigned)tpl, (unsigned long)age);
                            }
                        }
                    }
                }
                continue;
            }

            // Pass B: Stuck/orphaned enemy CMonster softlock recovery.
            if ((tmask & 0x211u) == 0x211u) {
                if (!fn_enemy(ch, obj)) {
                    continue;
                }
                if (((uap_vtbl_get_team_fn)ovt[0x0988 / sizeof(void *)])(obj) == 0) {
                    continue;
                }
                if (((uap_vtbl_is_dead_fn)ovt[0x0990 / sizeof(void *)])(obj)) {
                    continue;
                }
                __int64 hp = ((uap_vtbl_get_hp_fn)ovt[0x0AF0 / sizeof(void *)])(obj);
                int mx = fn_x(obj);
                int my = fn_y(obj);
                int mz = ((uap_vtbl_get_int_fn)ovt[0x01E0 / sizeof(void *)])(obj);
                int est = ((uap_vtbl_get_state_fn)ovt[0x0218 / sizeof(void *)])(obj);
                int invinc = (int)((uap_vtbl_bool_fn)ovt[0x09A0 / sizeof(void *)])(obj);
                BYTE is_boss = ((uap_vtbl_bool_fn)ovt[0x1798 / sizeof(void *)])(obj);
                int rank = *(INT32 *)((BYTE *)obj + 0x5EB0);
                void *m_anim = *(void **)((BYTE *)obj + 0x208);
                UINT32 anim_flags = (m_anim != NULL) ? *(UINT32 *)((BYTE *)m_anim + 0x598) : 0;
                BYTE has_hp_lock = ((BYTE *)obj)[0x66F0];

                int cond_zero_hp_alive = (hp <= 0);
                int cond_anim_frozen = ((anim_flags & 0x80u) != 0);
                int cond_stuck_invinc = (invinc != 0 && has_hp_lock == 0 && !is_boss && rank != 3 && rank != 8);
                int cond_oob_or_air = (mx < -20 || mx > 4000 || my < 20 || my > 1600 || mz > 120 ||
                                       !uap_has_nearby_walkable(ch, mx, my, NULL, NULL));

                if (!cond_zero_hp_alive && !cond_anim_frozen && !cond_stuck_invinc && !cond_oob_or_air) {
                    continue;
                }

                int slot = -1;
                int free_slot = -1;
                for (int g = 0; g < UAP_GUARD_MAX_TRACK; g++) {
                    if (g_uap_mon_guards[g].obj == obj) {
                        slot = g;
                        break;
                    }
                    if (free_slot < 0 && g_uap_mon_guards[g].obj == NULL) {
                        free_slot = g;
                    }
                }
                if (slot < 0) {
                    if (free_slot < 0) {
                        continue;
                    }
                    slot = free_slot;
                    g_uap_mon_guards[slot].obj = obj;
                    g_uap_mon_guards[slot].last_hp = hp;
                    g_uap_mon_guards[slot].last_x = mx;
                    g_uap_mon_guards[slot].last_y = my;
                    g_uap_mon_guards[slot].last_z = mz;
                    g_uap_mon_guards[slot].last_state = est;
                    g_uap_mon_guards[slot].stuck_since = now;
                    g_uap_mon_guards[slot].last_fix_tick = 0;
                    g_uap_mon_guards[slot].fix_count = 0;
                    mon_seen[slot] = 1;
                    continue;
                }

                mon_seen[slot] = 1;
                uap_mon_guard_t *gm = &g_uap_mon_guards[slot];
                int moved_dist = uap_iabs(mx - gm->last_x) + uap_iabs(my - gm->last_y);
                int hp_changed = (hp != gm->last_hp && hp > 1);
                if ((hp_changed || moved_dist > 25) &&
                    !cond_anim_frozen && !cond_zero_hp_alive && !cond_oob_or_air) {
                    gm->stuck_since = now;
                }
                gm->last_hp = hp;
                gm->last_x = mx;
                gm->last_y = my;
                gm->last_z = mz;
                gm->last_state = est;

                DWORD stuck_ms = now - gm->stuck_since;
                int ready = cond_zero_hp_alive
                    ? (stuck_ms >= 2500u)
                    : (all_idle_ms >= 5500u && stuck_ms >= 6000u);
                if (ready && gm->fix_count < 6 &&
                    (gm->last_fix_tick == 0 || (now - gm->last_fix_tick) >= 4000u)) {
                    if (m_anim != NULL) {
                        if ((anim_flags & 0x80u) != 0) {
                            fn_anim_set_pause(m_anim, 0);
                        }
                        if ((anim_flags & 0x40u) != 0) {
                            fn_anim_set_flag6(m_anim, 0);
                        }
                        uap_fix_anim_speed(m_anim, 40.0f, 100.0f);
                    }
                    if (cond_stuck_invinc) {
                        ((uap_vtbl_set_bool_fn)ovt[0x0998 / sizeof(void *)])(obj, 0);
                    }
                    if (cond_oob_or_air) {
                        int tx = lpx, ty = lpy;
                        if (!uap_has_nearby_walkable(ch, lpx, lpy, &tx, &ty)) {
                            tx = lpx;
                            ty = lpy;
                        }
                        ((uap_vtbl_set_pos_fn)ovt[0x01C0 / sizeof(void *)])(obj, tx, ty, 0);
                        ((uap_vtbl_set_int_fn)ovt[0x0C38 / sizeof(void *)])(obj, UAP_STATE_STAND);
                    } else if (cond_anim_frozen || cond_stuck_invinc) {
                        ((uap_vtbl_set_int_fn)ovt[0x0C38 / sizeof(void *)])(obj, UAP_STATE_STAND);
                    }
                    if (cond_zero_hp_alive) {
                        ((uap_vtbl_set_die_fn)ovt[0x1270 / sizeof(void *)])(obj, 1);
                    }
                    gm->last_fix_tick = now;
                    gm->fix_count++;
                    gm->stuck_since = now;
                    if (InterlockedIncrement(&g_uap_softlock_logs) <= 32) {
                        uap_log("uap: softlock_fix mon=%p hp=%lld pos=(%d,%d,%d) st=%d inv=%d fl=0x%X fix=%d\n",
                                obj, (long long)hp, mx, my, mz, est, invinc, (unsigned)anim_flags, gm->fix_count);
                    }
                }
            }
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            continue;
        }
    }

    for (int g = 0; g < UAP_GUARD_MAX_TRACK; g++) {
        if (!po_seen[g]) {
            g_uap_po_guards[g].obj = NULL;
            g_uap_po_guards[g].first_seen = 0;
        }
        if (!mon_seen[g]) {
            g_uap_mon_guards[g].obj = NULL;
            g_uap_mon_guards[g].stuck_since = 0;
            g_uap_mon_guards[g].last_fix_tick = 0;
            g_uap_mon_guards[g].fix_count = 0;
        }
    }
}

static int uap_is_movable(void *ch, int x, int y)
{
    if (ch == NULL || x < 0 || y < 20 || x > 4000 || y > 1600) {
        return 0;
    }
    __try {
        void **vt = *(void ***)ch;
        return ((uap_vtbl_is_movable_fn)vt[0x13E8 / sizeof(void *)])(ch, x, y) ? 1 : 0;
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 1;
    }
}

static int uap_has_nearby_walkable(void *ch, int x, int y, int *out_x, int *out_y)
{
    static const int offs[][2] = {
        { 0, 0 },
        { 64, 0 }, { -64, 0 }, { 0, 48 }, { 0, -48 },
        { 48, 36 }, { -48, 36 }, { 48, -36 }, { -48, -36 },
        { 110, 0 }, { -110, 0 }, { 0, 80 }, { 0, -80 }
    };
    for (int i = 0; i < (int)(sizeof(offs) / sizeof(offs[0])); i++) {
        int cx = x + offs[i][0];
        int cy = y + offs[i][1];
        if (uap_is_movable(ch, cx, cy)) {
            if (out_x != NULL) *out_x = cx;
            if (out_y != NULL) *out_y = cy;
            return 1;
        }
    }
    return 0;
}

static void uap_steer_towards(uap_slot_t *s, void *ch, int ax, int ay,
                              int gx, int gy, int stop_x, int start_x, int stop_y, int start_y)
{
    int dx = gx - ax;
    int dy = gy - ay;
    int adx = uap_iabs(dx);
    int ady = uap_iabs(dy);
    int want_x = s->move_dir_x;
    int want_y = s->move_dir_y;

    if (want_x == 0) {
        if (adx > start_x) {
            want_x = (dx > 0) ? 1 : -1;
        }
    } else {
        if (adx < stop_x) {
            want_x = 0;
        } else if (adx > stop_x + 16) {
            want_x = (dx > 0) ? 1 : -1;
        }
    }
    if (want_y == 0) {
        if (ady > start_y) {
            want_y = (dy > 0) ? 1 : -1;
        }
    } else {
        if (ady < stop_y) {
            want_y = 0;
        } else if (ady > stop_y + 12) {
            want_y = (dy > 0) ? 1 : -1;
        }
    }

    if (want_x == 0 && want_y == 0) {
        s->move_dir_x = 0;
        s->move_dir_y = 0;
        return;
    }

    int chosen_x = want_x;
    int chosen_y = want_y;
    int short_ok = uap_is_movable(ch, ax + want_x * 44, ay + want_y * 26);
    int med_ok = short_ok && uap_is_movable(ch, ax + want_x * 84, ay + want_y * 50);

    if (!med_ok) {
        int cur_dist = adx + ady * 3;
        int best_score = -0x3FFFFFFF;
        int found = 0;
        for (int ox = -1; ox <= 1; ox++) {
            for (int oy = -1; oy <= 1; oy++) {
                if (ox == 0 && oy == 0) continue;
                int sx = ax + ox * 44;
                int sy = ay + oy * 26;
                if (!uap_is_movable(ch, sx, sy)) continue;
                int next_dist = uap_iabs(gx - sx) + uap_iabs(gy - sy) * 3;
                int score = cur_dist - next_dist;
                if (uap_is_movable(ch, ax + ox * 84, ay + oy * 50)) {
                    score += 30;
                }
                if (ox == s->move_dir_x && oy == s->move_dir_y) {
                    score += 28;
                }
                if (score > best_score) {
                    best_score = score;
                    chosen_x = ox;
                    chosen_y = oy;
                    found = 1;
                }
            }
        }
        if (!found) {
            chosen_x = want_x;
            chosen_y = want_y;
        }
    }

    s->move_dir_x = chosen_x;
    s->move_dir_y = chosen_y;
    if (chosen_x != 0) {
        uap_press_key(s, (chosen_x > 0) ? UAP_VKEY_RIGHT : UAP_VKEY_LEFT);
    }
    if (chosen_y != 0) {
        uap_press_key(s, (chosen_y > 0) ? UAP_VKEY_DOWN : UAP_VKEY_UP);
    }
}

static int uap_select_desired_skill(uap_slot_t *s, void *ch, int adx, int ady, int is_big, int cluster_cnt, DWORD now)
{
    if (s == NULL || ch == NULL || s->off_count <= 0) {
        return 0;
    }
    void **vt = *(void ***)ch;
    uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
    uap_skill_on_cd_fn fn_cd = (uap_skill_on_cd_fn)(g_uap_exe + UAP_FN_SKILL_IS_ON_CD_RVA);
    uap_skill_is_cooltime_fn fn_cooltime = (uap_skill_is_cooltime_fn)(g_uap_exe + UAP_FN_SKILL_IS_COOLTIME_RVA);

    uap_combat_profile_t prof = uap_get_combat_profile(s->job, s->growtype);
    int sub_end = s->sub_skill_count;
    if (sub_end > s->off_count) {
        sub_end = s->off_count;
    }
    int base_cnt = s->off_count - sub_end;
    int prefer_base_first = (adx <= prof.base_max_x && ady <= prof.base_max_y && !is_big && cluster_cnt < 2 &&
                             base_cnt > 0 && ((s->next_skill_cursor & 3) == 3));
    int fallback_sid = 0;

    for (int phase = 0; phase < 2; phase++) {
        int do_base = prefer_base_first ? (phase == 0) : (phase == 1);
        if (!do_base) {
            if (sub_end > 0 && adx <= prof.skill_max_x && ady <= prof.skill_max_y) {
                int start = s->next_skill_cursor % sub_end;
                if (start < 0) start = 0;
                for (int off = 0; off < sub_end; off++) {
                    int k = (start + off) % sub_end;
                    int sid = s->off_skills[k];
                    if (sid <= 0) continue;
                    if (s->skill_fail_until[k] != 0 && (int)(s->skill_fail_until[k] - now) > 0) continue;
                    if (s->skill_cast_cd_until[k] != 0 && (int)(s->skill_cast_cd_until[k] - now) > 0) continue;
                    void *sk = fn_get_sk(ch, sid, 1);
                    if (sk == NULL || ((BYTE *)sk)[0x1D5D] == 0) continue;
                    if (fn_cooltime(sk, 0) != 0 || fn_cd(sk) != 0) continue;
                    if (sid == s->last_fired_sid && s->off_count > 1) {
                        fallback_sid = sid;
                        continue;
                    }
                    return sid;
                }
                if (!prefer_base_first && fallback_sid > 0) {
                    return fallback_sid;
                }
            }
        } else {
            if (adx <= prof.base_max_x && ady <= prof.base_max_y && base_cnt > 0) {
                int start = (s->next_skill_cursor >= sub_end) ? (s->next_skill_cursor - sub_end) % base_cnt : 0;
                for (int off = 0; off < base_cnt; off++) {
                    int k = sub_end + ((start + off) % base_cnt);
                    int sid = s->off_skills[k];
                    if (sid <= 0) continue;
                    if (s->skill_fail_until[k] != 0 && (int)(s->skill_fail_until[k] - now) > 0) continue;
                    if (s->skill_cast_cd_until[k] != 0 && (int)(s->skill_cast_cd_until[k] - now) > 0) continue;
                    void *sk = fn_get_sk(ch, sid, 1);
                    if (sk == NULL || ((BYTE *)sk)[0x1D5D] == 0) continue;
                    if (fn_cooltime(sk, 0) != 0 || fn_cd(sk) != 0) continue;
                    if (sid == s->last_fired_sid && s->off_count > 1) {
                        fallback_sid = sid;
                        continue;
                    }
                    return sid;
                }
            }
        }
    }
    return fallback_sid;
}

static void uap_ai_tick(uap_slot_t *s, void *ch)
{
    void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
    if (lp == NULL || ch == lp) {
        return;
    }
    uap_clear_keys(s);
    ((BYTE *)ch)[0x13F63] = 1;
    ((BYTE *)ch)[0x13F64] = 1;
    ((BYTE *)ch)[0x17158] = 0;
    ((BYTE *)ch)[0x1715A] = 0;
    ((BYTE *)ch)[0x16C78] = 0;
    if (s->cinput == NULL || *(void **)((BYTE *)ch + 0x14540) != s->cinput) {
        uap_ensure_private_cinput(s, ch, lp);
    } else {
        uap_wire_virtual_provider(s, s->cinput);
    }

    void **vt = *(void ***)ch;
    DWORD now = GetTickCount();
    int dead = (int)((uap_vtbl_is_dead_fn)vt[0x0990 / sizeof(void *)])(ch);
    int state = ((uap_vtbl_get_state_fn)vt[0x0218 / sizeof(void *)])(ch);
    __int64 hp = ((uap_vtbl_get_hp_fn)vt[0x0AF0 / sizeof(void *)])(ch);
    if (dead || state == UAP_STATE_DIE || hp <= 0) {
        if (s->dead_since_tick == 0) {
            s->dead_since_tick = now;
        }
        if ((now - s->dead_since_tick) >= 3500u) {
            uap_obj_get_pos_fn fn_rx = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_X_RVA);
            uap_obj_get_pos_fn fn_ry = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_Y_RVA);
            int rx = fn_rx(lp) + ((s->party_slot & 1) ? -36 : 36);
            int ry = fn_ry(lp);
            uap_revive_ai(s, ch, now);
            ((uap_vtbl_set_pos_fn)vt[0x01C0 / sizeof(void *)])(ch, rx, ry, 0);
            s->last_pos_x = rx;
            s->last_pos_y = ry;
        } else {
            s->move_dir_x = 0;
            s->move_dir_y = 0;
            s->last_hp = 0;
            uap_flush_cinput(s);
            return;
        }
    } else {
        s->dead_since_tick = 0;
    }
    int took_damage = (s->last_hp > 0 && hp < s->last_hp);
    s->last_hp = hp;
    {
        int cur_ms = uap_decrypt_read((const BYTE *)ch + 0x58F0);
        if (cur_ms > 0 && cur_ms < 950) {
            ((uap_vtbl_set_int_fn)vt[0x1808 / sizeof(void *)])(ch, 1250);
        }
    }
    if (state == UAP_STATE_STAND || state == UAP_STATE_MOVE) {
        uap_ensure_walk_enabled(ch);
    }
    {
        void *ch_anim = *(void **)((BYTE *)ch + 0x208);
        if (ch_anim != NULL) {
            if (state == 17) {
                uap_fix_anim_speed(ch_anim, 85.0f, 140.0f);
            } else {
                uap_fix_anim_speed(ch_anim, 40.0f, 100.0f);
            }
        }
    }

    uap_sync_phases(ch, lp);
    void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
    if (party != NULL && s->party_slot >= 0 && s->party_slot < 8) {
        ((BYTE *)party)[0x218 + s->party_slot] = 0;
        *(int *)((BYTE *)party + 0x220 + s->party_slot * 4) = 0;
    }
    int max_mp = ((uap_vtbl_get_mp_fn)vt[0x0B08 / sizeof(void *)])(ch);
    int cur_mp = ((uap_vtbl_get_mp_fn)vt[0x0B00 / sizeof(void *)])(ch);
    if (max_mp > 0 && cur_mp * 4 < max_mp) {
        ((uap_vtbl_set_mp_fn)vt[0x12B8 / sizeof(void *)])(ch, max_mp, 1);
    }

    uap_obj_get_pos_fn fn_x = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_X_RVA);
    uap_obj_get_pos_fn fn_y = (uap_obj_get_pos_fn)(g_uap_exe + UAP_FN_OBJ_GET_POS_Y_RVA);
    uap_anim_frame_fn fn_anim_frame = (uap_anim_frame_fn)(g_uap_exe + UAP_FN_ANIM_CUR_FRAME_RVA);
    uap_anim_is_end_fn fn_anim_end = (uap_anim_is_end_fn)(g_uap_exe + UAP_FN_ANIM_IS_END_RVA);
    int ax = fn_x(ch);
    int ay = fn_y(ch);
    int lpx = fn_x(lp);
    int lpy = fn_y(lp);

    if (s->fake_sm == NULL) {
        uap_ensure_fake_sm(s);
    }
    if (s->last_cmd_sid > 0 && (now - s->last_cmd_tick) >= 160u &&
        (state == UAP_STATE_STAND || state == UAP_STATE_MOVE || state == UAP_STATE_ATTACK)) {
        uap_mark_skill_failed(s, s->last_cmd_idx, now);
        if (InterlockedIncrement(&g_uap_cmd_diag_logs) <= 12) {
            uap_log("uap: cmd_timeout pslot=%d sid=%d st=%d\n", s->party_slot, s->last_cmd_sid, state);
        }
        s->last_cmd_sid = 0;
        s->last_cmd_idx = -1;
    }

    // Busy-state guards: never move, flip facing, or overlap casts mid-animation.
    if (state == UAP_STATE_DOWN) {
        s->want_cast = 0;
        s->want_cast_since = 0;
        s->want_backstep = 0;
        s->pending_buff_sid = 0;
        s->pending_buff_idx = -1;
        s->pending_buff_until = 0;
        s->atk_state_since = 0;
        s->busy_state = 0;
        if ((now - s->last_qr_tick) >= 1200) {
            s->want_qr = 1;
            if (uap_try_queue_skill(ch, UAP_SKILL_QUICK_REBOUND, 1, NULL, NULL, NULL, NULL) ||
                uap_try_queue_skill(ch, 190, 1, NULL, NULL, NULL, NULL)) {
                s->last_qr_tick = now;
                s->qr_hold_until = now + 900u;
                s->want_qr = 0;
            }
        }
        if (s->qr_hold_until != 0 && (int)(s->qr_hold_until - now) > 0) {
            uap_press_key(s, UAP_VKEY_JUMP);
        }
        s->move_dir_x = 0;
        s->move_dir_y = 0;
        uap_flush_cinput(s);
        return;
    }
    if (state == UAP_STATE_ATTACK) {
        s->busy_state = 0;
        s->busy_state_since = 0;
        s->busy_last_sid = 0;
        s->busy_last_idx = -1;
        s->qr_hold_until = 0;
        if (s->atk_state_since == 0) {
            s->atk_state_since = now;
        }
        DWORD max_atk_ms = (s->target != NULL) ? 620u : 260u;
        if (!took_damage && (now - s->atk_state_since) < max_atk_ms) {
            uap_combat_profile_t prof = uap_get_combat_profile(s->job, s->growtype);
            int tgt_valid = 0;
            int tdx = 0, tdy = 0, tz = 0;
            int t_invinc = 0;
            if (s->target != NULL) {
                __try {
                    void **tvt = *(void ***)s->target;
                    UINT32 tmask = *(UINT32 *)((BYTE *)s->target + 0x1AC);
                    int is_pillar = ((tmask & 0x200u) == 0 && (tmask & 0x21u) == 0x21u);
                    if ((is_pillar || !((uap_vtbl_is_dead_fn)tvt[0x0990 / sizeof(void *)])(s->target)) &&
                        ((uap_vtbl_get_hp_fn)tvt[0x0AF0 / sizeof(void *)])(s->target) > 0) {
                        tdx = fn_x(s->target) - ax;
                        tdy = fn_y(s->target) - ay;
                        tz = ((uap_vtbl_get_int_fn)tvt[0x01E0 / sizeof(void *)])(s->target);
                        t_invinc = (!is_pillar) ? (int)((uap_vtbl_bool_fn)tvt[0x09A0 / sizeof(void *)])(s->target) : 0;
                        tgt_valid = 1;
                    }
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    tgt_valid = 0;
                }
            }
            int atdx = uap_iabs(tdx);
            int atdy = uap_iabs(tdy);
            if (!tgt_valid || t_invinc || atdx > prof.skill_max_x || atdy > prof.skill_max_y || tz > 120 || tz < -40) {
                s->atk_state_since = 0;
                s->want_cast = 0;
                s->want_cast_since = 0;
                s->desired_skill_id = 0;
            } else {
                int armed_cancel = 0;
                if (s->off_count > 0 &&
                    (s->next_skill_ready_tick == 0 || (int)(now - s->next_skill_ready_tick) >= 0) &&
                    (now - s->atk_state_since) >= 380u) {
                    int cand_sid = uap_select_desired_skill(s, ch, atdx, atdy, 0, 1, now);
                    if (cand_sid > 0) {
                        int fdir = (tdx >= 0) ? 1 : 0;
                        if (atdx >= 4) {
                            ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, fdir);
                        }
                        if (!s->want_cast) {
                            s->want_cast_since = now;
                        }
                        s->want_cast = 1;
                        s->pending_cast_dir = fdir;
                        s->pending_adx = atdx;
                        s->pending_ady = atdy;
                        s->desired_skill_id = cand_sid;
                        s->pending_until_tick = now + 220u;
                        armed_cancel = 1;
                        uap_flush_cinput(s);
                        return;
                    }
                }
                if (!armed_cancel) {
                    if (atdx <= prof.atk_max_x + 15 && atdy <= prof.atk_max_y + 8 && tz <= 95) {
                        if (s->job != 10) {
                            if ((now - s->last_atk_tick) >= 85) {
                                s->last_atk_tick = now;
                                s->atk_pulse_phase ^= 1u;
                            }
                            if (s->atk_pulse_phase) {
                                uap_press_key(s, UAP_VKEY_ATTACK);
                            }
                            uap_flush_cinput(s);
                            return;
                        } else {
                            uap_flush_cinput(s);
                            return;
                        }
                    }
                    s->want_cast = 0;
                    s->want_cast_since = 0;
                    s->desired_skill_id = 0;
                }
            }
        }
        s->atk_state_since = 0;
    } else {
        s->atk_state_since = 0;
    }
    if (state != UAP_STATE_STAND && state != UAP_STATE_MOVE && state != UAP_STATE_ATTACK) {
        if (s->want_cast != 0 || s->last_cmd_sid > 0) {
            int fired_sid = s->last_cmd_sid;
            int fired_idx = s->last_cmd_idx;
            uap_mark_skill_succeeded(s, fired_idx, now);
            if (fired_sid > 0) {
                s->busy_last_sid = fired_sid;
                s->busy_last_idx = fired_idx;
            }
        }
        s->want_cast = 0;
        s->want_cast_since = 0;
        s->want_backstep = 0;
        s->pending_buff_sid = 0;
        s->pending_buff_idx = -1;
        s->pending_buff_until = 0;
        if (s->busy_state != state) {
            s->busy_state = state;
            s->busy_state_since = now;
            s->busy_progress_tick = now;
            s->busy_last_frame = -1;
            s->busy_last_x = ax;
            s->busy_last_y = ay;
            s->busy_confirm_tick = now;
            if (s->log_budget > 0) {
                s->log_budget--;
                uap_log("uap: cast_state pslot=%d st=%d sid=%d\n", s->party_slot, state, s->busy_last_sid);
            }
        }
        void *anim = *(void **)((BYTE *)ch + 0x208);
        int cur_frame = (anim != NULL) ? fn_anim_frame(anim) : -1;
        int anim_end = (anim != NULL) ? (int)fn_anim_end(anim) : 1;
        int move_d = ((ax - s->busy_last_x) < 0 ? (s->busy_last_x - ax) : (ax - s->busy_last_x)) +
                     ((ay - s->busy_last_y) < 0 ? (s->busy_last_y - ay) : (ay - s->busy_last_y));
        if (cur_frame != s->busy_last_frame || move_d >= 4) {
            s->busy_last_frame = cur_frame;
            s->busy_last_x = ax;
            s->busy_last_y = ay;
            s->busy_progress_tick = now;
        }
        if (s->qr_hold_until != 0 && (int)(s->qr_hold_until - now) > 0) {
            uap_press_key(s, UAP_VKEY_JUMP);
            uap_flush_cinput(s);
            return;
        }
        int is_cc = (state == UAP_STATE_DAMAGE || state == 9);
        int is_cast_buff = (state == 17);
        int is_cast_bar_buff = (state == 13);
        int is_active_buff_cast = (is_cast_buff || is_cast_bar_buff || uap_is_buff_sid(s, s->busy_last_sid) >= 0);
        int pulsed_once = (s->busy_confirm_tick != s->busy_state_since);
        if (!is_cc && !is_active_buff_cast && (now - s->busy_state_since) >= 750u && (now - s->busy_confirm_tick) >= 420u) {
            s->busy_confirm_tick = now;
            uap_press_key(s, (((now / 420u) & 1u) ? UAP_VKEY_ATTACK : UAP_VKEY_SKILL));
            pulsed_once = 1;
        }
        DWORD dur = now - s->busy_state_since;
        DWORD stall = now - s->busy_progress_tick;
        DWORD clean_stall_ms = is_cast_bar_buff ? 650u : (is_cast_buff ? 220u : 750u);
        DWORD clean_dur_ms   = is_cast_bar_buff ? 1600u : (is_cast_buff ? 300u : 650u);
        int clean_end = (!is_cc && anim_end != 0 && stall >= clean_stall_ms && dur >= clean_dur_ms);
        int hard_stuck = is_cc
            ? (stall >= 4500u && dur >= 4500u)
            : (is_cast_bar_buff
                ? (dur >= 3600u || stall >= 2200u)
                : (is_cast_buff
                    ? (dur >= 2400u || stall >= 1500u)
                    : ((stall >= 3200u || dur >= 9000u) && (pulsed_once || dur >= 1500u))));
        if (clean_end) {
            uap_force_stand_state(ch, s);
            uap_flush_cinput(s);
            return;
        }
        if (hard_stuck) {
            int stuck_sid = s->busy_last_sid;
            int stuck_idx = s->busy_last_idx;
            uap_force_stand_state(ch, s);
            if (!is_cc && stuck_idx >= 0) {
                uap_mark_skill_failed(s, stuck_idx, now);
            }
            if (InterlockedIncrement(&g_uap_unstuck_logs) <= 24) {
                uap_log("uap: skill_unstuck pslot=%d st=%d sid=%d dur=%lu stall=%lu end=%d\n",
                        s->party_slot, state, stuck_sid, (unsigned long)dur, (unsigned long)stall, anim_end);
            }
            uap_flush_cinput(s);
            return;
        }
        s->move_dir_x = 0;
        s->move_dir_y = 0;
        uap_flush_cinput(s);
        return;
    }

    s->busy_state = 0;
    s->busy_state_since = 0;
    s->busy_last_sid = 0;
    s->busy_last_idx = -1;
    s->qr_hold_until = 0;

    // Unified reachable enemy + passive hazard + boss mechanic scan.
    int my_slot_idx = (int)(s - g_uap_slots);
    uap_enemy_info_t enemies[32];
    int enemy_cnt = 0;

    int threat_level = 0;
    int threat_x = 0, threat_y = 0;
    int threat_is_hazard = 0;
    int passive_threat_lv = 0;
    int passive_threat_x = 0, passive_threat_y = 0;
    int close_enemies = 0;
    void *boss_obj = NULL;
    int boss_x = 0, boss_y = 0;
    int boss_casting = 0;
    int follow_safe_lp = 0;

    void *root = ((uap_get_obj_mgr_fn)(g_uap_exe + UAP_FN_GET_OBJ_MGR_RVA))();
    if (root != NULL) {
        void *list = ((uap_get_room_objs_fn)(g_uap_exe + UAP_FN_GET_ROOM_OBJS_RVA))(root, ch);
        if (list != NULL) {
            int cnt = ((uap_obj_list_cnt_fn)(g_uap_exe + UAP_FN_OBJ_LIST_COUNT_RVA))(list);
            int guard_owner = 1;
            for (int k = 0; k < my_slot_idx; k++) {
                if (g_uap_slots[k].active && g_uap_slots[k].ch != NULL) {
                    guard_owner = 0;
                    break;
                }
            }
            if (guard_owner && cnt > 0) {
                void *guard_map = s->cur_map;
                if (s->stage != NULL) {
                    void *live_gmap = *(void **)((BYTE *)s->stage + 0xC0);
                    if (live_gmap != NULL) {
                        guard_map = live_gmap;
                    }
                }
                uap_softlock_guard(ch, lp, guard_map, list, cnt, lpx, lpy, now);
            }
            uap_obj_list_at_fn fn_at = (uap_obj_list_at_fn)(g_uap_exe + UAP_FN_OBJ_LIST_AT_RVA);
            uap_obj_is_enemy_fn fn_enemy = (uap_obj_is_enemy_fn)(g_uap_exe + UAP_FN_OBJ_IS_ENEMY_RVA);
            for (int i = 0; i < cnt; i++) {
                void *obj = fn_at(list, i);
                if (obj == NULL || obj == ch || obj == lp) {
                    continue;
                }
                __try {
                    UINT32 tmask = *(UINT32 *)((BYTE *)obj + 0x1AC);
                    int is_monster = ((tmask & 0x211u) == 0x211u);
                    int is_enemy_ai = ((tmask & 0x111u) == 0x111u);
                    int is_passive_pillar = 0;
                    if (!is_monster && !is_enemy_ai && (tmask & 0x21u) == 0x21u && (tmask & 0x200u) == 0) {
                        void **ovt_p = *(void ***)obj;
                        BYTE *cpillar_vt = g_uap_exe + 0x76E3208;
                        UINT32 ptpl = *(UINT32 *)((BYTE *)obj + 0x2400);
                        int is_hell_tpl = (ptpl == 30528u || ptpl == 16012u || ptpl == 16013u || ptpl == 16057u || ptpl == 109054514u);
                        if ((BYTE *)ovt_p == cpillar_vt) {
                            UINT32 phase = *(UINT32 *)((BYTE *)obj + 0x1930);
                            if (phase < 9u) {
                                is_passive_pillar = 1;
                            }
                        } else if (is_hell_tpl) {
                            is_passive_pillar = 1;
                        }
                    }
                    if (is_monster || is_enemy_ai || is_passive_pillar) {
                        if (!fn_enemy(ch, obj)) {
                            continue;
                        }
                        void **ovt = *(void ***)obj;
                        if (!is_passive_pillar && ((uap_vtbl_is_dead_fn)ovt[0x0990 / sizeof(void *)])(obj)) {
                            continue;
                        }
                        if (((uap_vtbl_get_team_fn)ovt[0x0988 / sizeof(void *)])(obj) == 0) {
                            continue;
                        }
                        __int64 ehp = ((uap_vtbl_get_hp_fn)ovt[0x0AF0 / sizeof(void *)])(obj);
                        if (ehp <= 0) {
                            continue;
                        }
                        __int64 emax_hp = ((uap_vtbl_get_hp_fn)ovt[0x0AF8 / sizeof(void *)])(obj);
                        int ex = fn_x(obj);
                        int ey = fn_y(obj);
                        int ez = ((uap_vtbl_get_int_fn)ovt[0x01E0 / sizeof(void *)])(obj);
                        if (ex < -20 || ey < 20 || ex > 4000 || ey > 1600 || ez > 260) {
                            continue;
                        }
                        if (!uap_has_nearby_walkable(ch, ex, ey, NULL, NULL)) {
                            continue;
                        }
                        int invinc = (!is_passive_pillar) ? (int)((uap_vtbl_bool_fn)ovt[0x09A0 / sizeof(void *)])(obj) : 0;
                        int adx_e = uap_iabs(ex - ax);
                        int ady_e = uap_iabs(ey - ay);

                        int tier = 0;
                        if (is_monster) {
                            BYTE is_boss = ((uap_vtbl_bool_fn)ovt[0x1798 / sizeof(void *)])(obj);
                            BYTE is_named = ((uap_vtbl_bool_fn)ovt[0x1790 / sizeof(void *)])(obj);
                            int rank = *(INT32 *)((BYTE *)obj + 0x5EB0);
                            if (is_boss || rank == 3 || rank == 8) {
                                tier = 2;
                            } else if (is_named || rank == 1 || rank == 2 || rank == 6 || rank == 7) {
                                tier = 1;
                            }
                        } else {
                            /* Enemy APCs (0x111) and Hell Pillars take elite priority. */
                            tier = 1;
                        }

                        int est = 0;
                        int edir = 0;
                        if (!is_passive_pillar) {
                            est = ((uap_vtbl_get_state_fn)ovt[0x0218 / sizeof(void *)])(obj);
                            edir = ((uap_vtbl_get_int_fn)ovt[0x02D0 / sizeof(void *)])(obj);
                            int is_special = (est != 0 && est != 1 && est != 3 && est != 4 && est != 5 && est != 8 && est != 14);
                            int is_atk = (est == 8);
                            int in_front = (edir == 1 && ax >= ex - 25) || (edir == 0 && ax <= ex + 25);

                            if (tier == 2 && is_special) {
                                boss_obj = obj;
                                boss_x = ex;
                                boss_y = ey;
                                boss_casting = 1;
                            }
                            if (adx_e <= 115 && ady_e <= 55) {
                                close_enemies++;
                            }
                            if (tier >= 1 && is_special && ((adx_e <= 230 && ady_e <= 85) || (in_front && adx_e <= 300 && ady_e <= 90))) {
                                if (threat_level < 3) {
                                    threat_level = 3;
                                    threat_x = ex;
                                    threat_y = ey;
                                    threat_is_hazard = 0;
                                }
                            } else if (!invinc && (is_special || (is_atk && in_front)) && adx_e <= 160 && ady_e <= 56) {
                                if (threat_level < 2) {
                                    threat_level = 2;
                                    threat_x = ex;
                                    threat_y = ey;
                                    threat_is_hazard = 0;
                                }
                            }
                        } else if (adx_e <= 115 && ady_e <= 55) {
                            close_enemies++;
                        }

                        if (enemy_cnt < 32) {
                            int unhittable = (invinc || ez > 125 || ez < -40 || (!is_passive_pillar && est == 14)) ? 1 : 0;
                            enemies[enemy_cnt].obj = obj;
                            enemies[enemy_cnt].x = ex;
                            enemies[enemy_cnt].y = ey;
                            enemies[enemy_cnt].z = ez;
                            enemies[enemy_cnt].hp = ehp;
                            enemies[enemy_cnt].max_hp = emax_hp;
                            enemies[enemy_cnt].tier = tier;
                            enemies[enemy_cnt].state = est;
                            enemies[enemy_cnt].dir = edir;
                            enemies[enemy_cnt].invinc = invinc;
                            enemies[enemy_cnt].unhittable = unhittable;
                            enemies[enemy_cnt].is_pillar = is_passive_pillar;
                            enemies[enemy_cnt].cluster_cnt = 0;
                            enemies[enemy_cnt].cluster_cx = ex;
                            enemies[enemy_cnt].cluster_cy = ey;
                            enemy_cnt++;
                        }
                    } else if ((tmask & 0x21u) == 0x21u && (tmask & 0x200u) == 0) {
                        if (*(int *)((BYTE *)obj + 0xE10) > 0 &&
                            *(void **)((BYTE *)obj + 0x870) != NULL &&
                            fn_enemy(ch, obj)) {
                            void *oanim = *(void **)((BYTE *)obj + 0x208);
                            if (oanim != NULL && fn_anim_end(oanim)) {
                                continue;
                            }
                            int ox = fn_x(obj);
                            int oy = fn_y(obj);
                            int odx = uap_iabs(ox - ax);
                            int ody = uap_iabs(oy - ay);
                            if (odx <= 145 && ody <= 60) {
                                passive_threat_lv = 3;
                                passive_threat_x = ox;
                                passive_threat_y = oy;
                            }
                        }
                    }
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    continue;
                }
            }
        }
    }

    if (enemy_cnt > 0 && passive_threat_lv >= 3 && threat_level < 3) {
        threat_level = 3;
        threat_x = passive_threat_x;
        threat_y = passive_threat_y;
        threat_is_hazard = 1;
    }

    // Cluster density & multi-factor target scoring.
    int lp_dir = 1;
    __try {
        void **lpvt = *(void ***)lp;
        lp_dir = ((uap_vtbl_get_int_fn)lpvt[0x02D0 / sizeof(void *)])(lp);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        lp_dir = 1;
    }

    void *best = NULL;
    int best_x = 0, best_y = 0, best_z = 0;
    int best_tier = 0;
    int best_dir = 0;
    int best_invinc = 0;
    int best_unhittable = 0;
    int best_cluster = 0;
    int best_cluster_cx = 0, best_cluster_cy = 0;
    int best_score = 0x7FFFFFFF;
    for (int i = 0; i < enemy_cnt; i++) {
        int c = 0;
        int sum_x = enemies[i].x;
        int sum_y = enemies[i].y;
        for (int j = 0; j < enemy_cnt; j++) {
            if (i == j) continue;
            if (!enemies[j].invinc && !enemies[j].unhittable &&
                uap_iabs(enemies[j].x - enemies[i].x) <= 185 &&
                uap_iabs(enemies[j].y - enemies[i].y) <= 60) {
                sum_x += enemies[j].x;
                sum_y += enemies[j].y;
                c++;
            }
        }
        enemies[i].cluster_cnt = c;
        enemies[i].cluster_cx = sum_x / (c + 1);
        enemies[i].cluster_cy = sum_y / (c + 1);

        int adx_i = uap_iabs(enemies[i].x - ax);
        int ady_i = uap_iabs(enemies[i].y - ay);
        int sc = adx_i + ady_i * 3;
        if (ady_i <= 36) {
            sc -= 45;
        }
        if (enemies[i].obj == s->target && !enemies[i].invinc && !enemies[i].unhittable) {
            if ((int)(s->target_lock_until - now) > 0) {
                sc -= 260;
            } else if (adx_i <= 360 && ady_i <= 140) {
                sc -= 110;
            }
        }
        if (enemies[i].tier == 2) {
            sc -= 220;
        } else if (enemies[i].tier == 1) {
            sc -= 115;
        }
        int is_crit_low = 0;
        if (enemies[i].max_hp > 0 && enemies[i].hp > 0 && enemies[i].hp < enemies[i].max_hp) {
            if (enemies[i].hp * 100 <= enemies[i].max_hp * 25) {
                sc -= 210;
                is_crit_low = 1;
            } else if (enemies[i].hp * 100 <= enemies[i].max_hp * 55) {
                sc -= 115;
            }
        }
        sc -= 50 * ((c > 4) ? 4 : c);
        int lp_dx = enemies[i].x - lpx;
        int lp_dy = enemies[i].y - lpy;
        int in_lp_front = ((lp_dir == 1 && lp_dx >= -30 && lp_dx <= 320) ||
                           (lp_dir == 0 && lp_dx <= 30 && lp_dx >= -320));
        if (in_lp_front && uap_iabs(lp_dy) <= 90) {
            sc -= 140;
        } else if (uap_iabs(lp_dx) + uap_iabs(lp_dy) * 2 <= 340) {
            sc -= 75;
        }
        if (enemies[i].invinc) {
            sc += 2800;
        } else if (enemies[i].unhittable) {
            sc += 1400;
        }
        if (enemies[i].z > 105) {
            sc += 900;
        }
        if (enemies[i].tier == 0 && !is_crit_low && enemy_cnt > 1) {
            for (int k = 0; k < UAP_MAX_SLOTS; k++) {
                if (k != my_slot_idx && g_uap_slots[k].active && g_uap_slots[k].target == enemies[i].obj) {
                    sc += 110;
                    break;
                }
            }
        }
        if (sc < best_score) {
            best_score = sc;
            best = enemies[i].obj;
            best_x = enemies[i].x;
            best_y = enemies[i].y;
            best_z = enemies[i].z;
            best_tier = enemies[i].tier;
            best_dir = enemies[i].dir;
            best_invinc = enemies[i].invinc;
            best_unhittable = enemies[i].unhittable;
            best_cluster = c;
            best_cluster_cx = enemies[i].cluster_cx;
            best_cluster_cy = enemies[i].cluster_cy;
        }
    }
    if (best == NULL) {
        s->target = NULL;
        s->target_lock_until = 0;
        s->target_prev_tick = 0;
        s->target_vx = 0;
        s->target_vy = 0;
    } else if (best != s->target) {
        s->target = best;
        s->target_lock_until = now + 1400u;
        s->target_prev_x = best_x;
        s->target_prev_y = best_y;
        s->target_prev_tick = now;
        s->target_vx = 0;
        s->target_vy = 0;
    } else {
        DWORD dt = now - s->target_prev_tick;
        if (dt > 450u) {
            s->target_prev_x = best_x;
            s->target_prev_y = best_y;
            s->target_prev_tick = now;
            s->target_vx = 0;
            s->target_vy = 0;
        } else if (dt >= 40u) {
            int nvx = ((best_x - s->target_prev_x) * 1000) / (int)dt;
            int nvy = ((best_y - s->target_prev_y) * 1000) / (int)dt;
            if (nvx > 500) nvx = 500;
            else if (nvx < -500) nvx = -500;
            if (nvy > 300) nvy = 300;
            else if (nvy < -300) nvy = -300;
            s->target_vx = (s->target_vx + nvx) / 2;
            s->target_vy = (s->target_vy + nvy) / 2;
            s->target_prev_x = best_x;
            s->target_prev_y = best_y;
            s->target_prev_tick = now;
        }
    }

    // Portal-snap runs AFTER enemy scan so standing near an entrance door while
    // enemies/pillars remain alive never freezes AI teammates; only snap when the
    // room is cleared or the player holds inside a door rect for >= 1.8s.
    {
        void *cur_map = s->cur_map;
        if (s->stage != NULL) {
            void *live_map = *(void **)((BYTE *)s->stage + 0xC0);
            if (live_map != NULL) {
                cur_map = live_map;
            }
        }
        int lp_in_door = 0;
        if (cur_map != NULL) {
            uap_map_has_door_fn fn_has_door = (uap_map_has_door_fn)(g_uap_exe + UAP_FN_MAP_HAS_DOOR_RVA);
            uap_map_door_rect_fn fn_rect = (uap_map_door_rect_fn)(g_uap_exe + UAP_FN_MAP_DOOR_RECT_RVA);
            uap_obj_in_rect_fn fn_in = (uap_obj_in_rect_fn)(g_uap_exe + UAP_FN_OBJ_IN_RECT_RVA);
            for (int dir = 0; dir < 4; dir++) {
                if (!fn_has_door(cur_map, dir)) continue;
                void *rect = fn_rect(cur_map, dir);
                if (rect == NULL) continue;
                if (fn_in(lp, rect)) {
                    lp_in_door = 1;
                    if (s->lp_in_door_since == 0) {
                        s->lp_in_door_since = now;
                    }
                    if (enemy_cnt == 0 || (now - s->lp_in_door_since) >= 2500u) {
                        if (!fn_in(ch, rect)) {
                            if (state != UAP_STATE_STAND && state != UAP_STATE_MOVE && state != UAP_STATE_DIE) {
                                uap_force_stand_state(ch, s);
                            }
                            ((uap_vtbl_set_pos_fn)vt[0x01C0 / sizeof(void *)])(ch, lpx, lpy, 0);
                            s->last_pos_x = lpx;
                            s->last_pos_y = lpy;
                            if (s->log_budget > 0) {
                                s->log_budget--;
                                uap_log("uap: doorsnap pslot=%d dir=%d to=(%d,%d) cleared=%d\n", s->party_slot, dir, lpx, lpy, enemy_cnt == 0 ? 1 : 0);
                            }
                        }
                        s->move_dir_x = 0;
                        s->move_dir_y = 0;
                        s->stuck_since_tick = 0;
                        s->avoid_until_tick = 0;
                        s->dodge_until_tick = 0;
                        uap_flush_cinput(s);
                        return;
                    }
                    break;
                }
            }
        }
        if (!lp_in_door) {
            s->lp_in_door_since = 0;
        }
    }

    if (boss_casting && boss_obj != NULL) {
        int lp_boss_dist = uap_iabs(lpx - boss_x) + uap_iabs(lpy - boss_y);
        int ai_boss_dist = uap_iabs(ax - boss_x) + uap_iabs(ay - boss_y);
        if (lp_boss_dist >= 320 && ai_boss_dist <= 240) {
            follow_safe_lp = 1;
            threat_level = 3;
            threat_x = boss_x;
            threat_y = boss_y;
            threat_is_hazard = 0;
        }
    }
    if (took_damage && best != NULL && threat_level < 2) {
        threat_level = 2;
        threat_x = best_x;
        threat_y = best_y;
        threat_is_hazard = 0;
    } else if (close_enemies >= 3 && threat_level < 1) {
        threat_level = 1;
        threat_x = best_x;
        threat_y = best_y;
    }

    // Active walkable-aware evasion & boss mechanic dodging BEFORE offensive combat.
    if (enemy_cnt > 0 && threat_level >= 2 &&
        (s->dodge_cd_until == 0 || (int)(now - s->dodge_cd_until) >= 0) &&
        (int)(s->dodge_until_tick - now) <= 0) {
        int edx = 0, edy = 0;
        if (follow_safe_lp) {
            int dx_lp = lpx - ax;
            int dy_lp = lpy - ay;
            if (dx_lp > 24) edx = 1;
            else if (dx_lp < -24) edx = -1;
            if (dy_lp > 14) edy = 1;
            else if (dy_lp < -14) edy = -1;
        } else {
            int pref_y = (ay != threat_y) ? ((ay > threat_y) ? 1 : -1) : ((lpy >= ay) ? 1 : -1);
            int pref_x = (ax >= threat_x) ? 1 : -1;
            int tdx = uap_iabs(threat_x - ax);
            if (uap_is_movable(ch, ax, ay + pref_y * 48)) {
                edy = pref_y;
                if (tdx <= 120 && uap_is_movable(ch, ax + pref_x * 72, ay + edy * 48)) {
                    edx = pref_x;
                }
            } else if (uap_is_movable(ch, ax, ay - pref_y * 48)) {
                edy = -pref_y;
                if (tdx <= 120 && uap_is_movable(ch, ax + pref_x * 72, ay + edy * 48)) {
                    edx = pref_x;
                }
            } else if (uap_is_movable(ch, ax + pref_x * 72, ay)) {
                edx = pref_x;
                edy = 0;
            } else if (uap_is_movable(ch, ax - pref_x * 72, ay)) {
                edx = -pref_x;
                edy = 0;
            } else {
                edy = pref_y;
            }
        }
        s->dodge_dir_x = edx;
        s->dodge_dir_y = edy;
        s->dodge_until_tick = now + (threat_level >= 3 ? 480u : 340u);
        s->dodge_cd_until = now + (threat_level >= 3 ? 1100u : 1500u);
        s->want_cast = 0;
        s->want_cast_since = 0;
        s->pending_buff_sid = 0;
        s->pending_buff_idx = -1;
        s->pending_buff_until = 0;
        int bs_armed = 0;
        int tdx_bs = uap_iabs(threat_x - ax);
        int tdy_bs = uap_iabs(threat_y - ay);
        int bs_face = (threat_x >= ax) ? 1 : 0;
        int bs_land_x = ax + ((bs_face == 1) ? -90 : 90);
        if ((s->backstep_cd_until == 0 || (int)(now - s->backstep_cd_until) >= 0) &&
            !follow_safe_lp && tdx_bs <= 135 && tdy_bs <= 55 &&
            uap_is_movable(ch, bs_land_x, ay)) {
            s->want_backstep = 1;
            s->backstep_face_dir = bs_face;
            bs_armed = 1;
        } else if (threat_is_hazard && tdx_bs <= 75 && tdy_bs <= 45 &&
                   (s->jump_cd_until == 0 || (int)(now - s->jump_cd_until) >= 0)) {
            uap_press_key(s, UAP_VKEY_JUMP);
            s->jump_cd_until = now + 2200u;
        }
        if (InterlockedIncrement(&g_uap_dodge_logs) <= 24) {
            uap_log("uap: dodge pslot=%d lv=%d haz=%d lp_safe=%d dir=(%d,%d) bs=%d\n",
                    s->party_slot, threat_level, threat_is_hazard, follow_safe_lp, edx, edy, bs_armed);
        }
    }
    if (s->dodge_until_tick != 0 && (int)(s->dodge_until_tick - now) > 0) {
        s->want_cast = 0;
        s->want_cast_since = 0;
        s->pending_buff_sid = 0;
        s->pending_buff_idx = -1;
        s->pending_buff_until = 0;
        if (s->dodge_dir_x != 0) {
            uap_press_key(s, (s->dodge_dir_x > 0) ? UAP_VKEY_RIGHT : UAP_VKEY_LEFT);
        }
        if (s->dodge_dir_y != 0) {
            uap_press_key(s, (s->dodge_dir_y > 0) ? UAP_VKEY_DOWN : UAP_VKEY_UP);
        }
        s->last_pos_x = ax;
        s->last_pos_y = ay;
        s->stuck_since_tick = now;
        s->progress_since_tick = now;
        uap_flush_cinput(s);
        return;
    }

    // Native Self & Party Buff Scheduler (CheckCommand -> UseSkill -> SetState).
    // Runs after threat/dodge checks so AI never stands still to buff inside boss attacks.
    if (s->pending_buff_sid > 0) {
        if ((int)(now - s->pending_buff_until) >= 0) {
            if (s->pending_buff_idx >= 0 && s->pending_buff_idx < s->buff_count) {
                uap_buff_entry_t *fb = &s->buffs[s->pending_buff_idx];
                if (fb->fail_cnt < 5) fb->fail_cnt++;
                fb->next_try_tick = now + ((fb->fail_cnt >= 2) ? 45000u : 12000u);
            }
            s->pending_buff_sid = 0;
            s->pending_buff_idx = -1;
            s->pending_buff_until = 0;
        } else {
            s->want_cast = 0;
            s->want_cast_since = 0;
            s->move_dir_x = 0;
            s->move_dir_y = 0;
            uap_flush_cinput(s);
            return;
        }
    }
    if (s->buff_count > 0 &&
        (s->buff_global_cd_until == 0 || (int)(now - s->buff_global_cd_until) >= 0) &&
        (state == UAP_STATE_STAND || state == UAP_STATE_MOVE)) {
        __int64 max_hp = ((uap_vtbl_get_hp_fn)vt[0x0AF8 / sizeof(void *)])(ch);
        __int64 lp_hp = 0, lp_max_hp = 0;
        __try {
            void **lpvt = *(void ***)lp;
            lp_hp = ((uap_vtbl_get_hp_fn)lpvt[0x0AF0 / sizeof(void *)])(lp);
            lp_max_hp = ((uap_vtbl_get_hp_fn)lpvt[0x0AF8 / sizeof(void *)])(lp);
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            lp_hp = 0;
            lp_max_hp = 0;
        }
        int need_heal = (max_hp > 0 && hp * 100 < max_hp * 78) ||
                        (lp_max_hp > 0 && lp_hp > 0 && lp_hp * 100 < lp_max_hp * 78);
        int lp_dist = uap_iabs(lpx - ax) + uap_iabs(lpy - ay);
        uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
        uap_skill_on_cd_fn fn_cd = (uap_skill_on_cd_fn)(g_uap_exe + UAP_FN_SKILL_IS_ON_CD_RVA);
        uap_skill_is_cooltime_fn fn_cooltime = (uap_skill_is_cooltime_fn)(g_uap_exe + UAP_FN_SKILL_IS_COOLTIME_RVA);

        for (int i = 0; i < s->buff_count; i++) {
            uap_buff_entry_t *b = &s->buffs[i];
            if (b->fail_cnt >= 3) continue;
            if (b->next_try_tick != 0 && (int)(b->next_try_tick - now) > 0) continue;
            if ((b->flags & UAP_BUFF_FLAG_HEAL) && !need_heal) continue;
            int ready = 0;
            __try {
                void *sk = fn_get_sk(ch, b->skill_id, 1);
                if (sk != NULL && ((BYTE *)sk)[0x1D5D] != 0 &&
                    fn_cooltime(sk, 0) == 0 && fn_cd(sk) == 0) {
                    ready = 1;
                }
            } __except (EXCEPTION_EXECUTE_HANDLER) {
                ready = 0;
            }
            if (!ready) continue;
            if ((b->flags & UAP_BUFF_FLAG_PARTY) && lp_dist > 460) {
                if (enemy_cnt == 0 || (b->flags & UAP_BUFF_FLAG_HEAL)) {
                    uap_steer_towards(s, ch, ax, ay, lpx, lpy, 90, 140, 40, 60);
                    uap_flush_cinput(s);
                    return;
                }
                continue;
            }
            int bdir = (b->flags & (UAP_BUFF_FLAG_PARTY | UAP_BUFF_FLAG_ALLY_TARGET))
                ? ((lpx >= ax) ? 1 : 0)
                : ((best != NULL && best_x < ax) ? 0 : 1);
            ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, bdir);
            s->pending_buff_sid = b->skill_id;
            s->pending_buff_idx = i;
            s->pending_cast_dir = bdir;
            s->pending_buff_since = now;
            s->pending_buff_until = now + 260u;
            s->want_cast = 0;
            s->want_cast_since = 0;
            s->move_dir_x = 0;
            s->move_dir_y = 0;
            uap_clear_keys(s);
            uap_flush_cinput(s);
            return;
        }
    }

    int cast_ok = 0;
    int did_basic_atk = 0;
    int log_dx = 0, log_dy = 0;

    if (best != NULL) {
        uap_combat_profile_t prof = uap_get_combat_profile(s->job, s->growtype);
        int is_big = (best_tier >= 1);
        int dx = best_x - ax;
        int dy = best_y - ay;
        log_dx = dx;
        log_dy = dy;
        int adx = uap_iabs(dx);
        int ady = uap_iabs(dy);

        // Motion lead (120ms, clamped) + AoE cluster centroid pull.
        int lead_x = (s->target_vx * 120) / 1000;
        int lead_y = (s->target_vy * 120) / 1000;
        if (lead_x > 55) lead_x = 55;
        else if (lead_x < -55) lead_x = -55;
        if (lead_y > 26) lead_y = 26;
        else if (lead_y < -26) lead_y = -26;
        int aim_x = best_x + lead_x;
        int aim_y = best_y + lead_y;
        if (!best_invinc && best_cluster >= 2) {
            int pull_x = (best_cluster_cx - aim_x) / 2;
            int pull_y = (best_cluster_cy - aim_y) / 2;
            if (pull_x > 48) pull_x = 48;
            else if (pull_x < -48) pull_x = -48;
            if (pull_y > 22) pull_y = 22;
            else if (pull_y < -22) pull_y = -22;
            aim_x += pull_x;
            aim_y += pull_y;
        }
        if (!uap_is_movable(ch, aim_x, aim_y)) {
            aim_x = best_x;
            aim_y = best_y;
        }
        s->target_aim_x = aim_x;
        s->target_aim_y = aim_y;

        int goal_x = aim_x;
        int goal_y = aim_y;
        if (best_invinc) {
            int side = (ax < best_x) ? -1 : 1;
            goal_x = best_x + side * 185;
            if (!uap_is_movable(ch, goal_x, goal_y)) {
                goal_x = best_x - side * 185;
            }
            if (!uap_is_movable(ch, goal_x, goal_y)) {
                uap_has_nearby_walkable(ch, best_x, best_y, &goal_x, &goal_y);
            }
        } else if (adx <= prof.skill_max_x && adx >= 32 && ady > (prof.skill_max_y - 6) &&
                   uap_is_movable(ch, ax, aim_y)) {
            // Prioritize snapping into the target's Y-lane before firing.
            goal_x = ax;
            goal_y = aim_y;
        } else {
            int side = (ax < aim_x) ? -1 : 1;
            if (is_big) {
                int back_side = (best_dir == 1) ? -1 : 1;
                side = (s->party_slot & 1) ? back_side : -back_side;
            }
            goal_x = aim_x + side * prof.ideal_x;
            goal_y = aim_y + (is_big ? ((s->party_slot == 1) ? -10 : (s->party_slot == 2 ? 10 : 0)) : 0);
            if (!uap_is_movable(ch, goal_x, goal_y)) {
                goal_x = aim_x - side * prof.ideal_x;
            }
            if (!uap_is_movable(ch, goal_x, goal_y)) {
                uap_has_nearby_walkable(ch, best_x, best_y, &goal_x, &goal_y);
            }
        }

        if (uap_iabs(goal_x - ax) > 210) {
            ((uap_vtbl_set_int_fn)vt[0x1808 / sizeof(void *)])(ch, 1520);
        }

        if (!best_invinc && prof.is_ranged == 0 && adx < 26 && ady <= 34) {
            uap_steer_towards(s, ch, ax, ay, goal_x, goal_y, 12, 18, 8, 18);
        } else {
            uap_steer_towards(s, ch, ax, ay, goal_x, goal_y, prof.stop_x, prof.start_x, 8, 18);
        }

        if (best_invinc || best_unhittable) {
            s->want_cast = 0;
            s->want_cast_since = 0;
            s->desired_skill_id = 0;
        } else {
            if (s->combat_mode == UAP_COMBAT_SKILL_WINDOW && s->skill_burst_rem <= 0) {
                s->skill_burst_rem = (prof.is_ranged >= 2) ? (is_big ? 3 : 2) : (is_big ? 2 : 1);
            }
            if (s->combat_mode == UAP_COMBAT_ATK_WEAVE && s->job != 10) {
                s->want_cast = 0;
                s->want_cast_since = 0;
                if ((int)(s->atk_weave_until - now) <= 0 || adx > prof.atk_max_x + 25 || ady > prof.atk_max_y + 12) {
                    s->combat_mode = UAP_COMBAT_SKILL_WINDOW;
                    s->skill_burst_rem = (prof.is_ranged >= 2) ? (is_big ? 3 : 2) : (is_big ? 2 : 1);
                } else if (adx <= prof.atk_max_x && ady <= prof.atk_max_y && best_z <= 95 && (now - s->last_atk_tick) >= 260) {
                    if (adx >= 4) {
                        ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, (dx >= 0) ? 1 : 0);
                    }
                    uap_clear_keys(s);
                    s->move_dir_x = 0;
                    s->move_dir_y = 0;
                    did_basic_atk = 1;
                    uap_start_standing_attack(ch);
                    uap_press_key(s, UAP_VKEY_ATTACK);
                    s->last_atk_tick = now;
                    if (s->log_budget > 0) {
                        s->log_budget--;
                        uap_log("uap: basic_atk pslot=%d ch=%p dist=(%d,%d)\n", s->party_slot, ch, dx, dy);
                    }
                }
            }
            if (s->combat_mode == UAP_COMBAT_SKILL_WINDOW) {
                if (!best_unhittable && best_z <= 115 &&
                    adx <= prof.skill_max_x && ady <= prof.skill_max_y &&
                    uap_iabs(aim_y - ay) <= prof.skill_max_y + 10 &&
                    s->off_count > 0 &&
                    (s->next_skill_ready_tick == 0 || (int)(now - s->next_skill_ready_tick) >= 0) &&
                    s->fake_sm != NULL) {
                    int any_ready = 0;
                    for (int k = 0; k < s->off_count; k++) {
                        if (s->skill_fail_until[k] != 0 && (int)(s->skill_fail_until[k] - now) > 0) {
                            continue;
                        }
                        if (s->skill_cast_cd_until[k] != 0 && (int)(s->skill_cast_cd_until[k] - now) > 0) {
                            continue;
                        }
                        any_ready = 1;
                        break;
                    }
                    if (!any_ready) {
                        for (int i = 0; i < s->off_count; i++) {
                            if (s->skill_fail_cnt[i] < 3) {
                                s->skill_fail_until[i] = 0;
                                s->skill_cast_cd_until[i] = 0;
                            }
                        }
                    }
                    int dsid = uap_select_desired_skill(s, ch, adx, ady, is_big, best_cluster, now);
                    if (dsid > 0) {
                        if (adx >= 4) {
                            ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, (dx >= 0) ? 1 : 0);
                        }
                        if (!s->want_cast) {
                            s->want_cast_since = now;
                        }
                        s->desired_skill_id = dsid;
                        s->want_cast = 1;
                        s->pending_cast_dir = (dx >= 0) ? 1 : 0;
                        s->pending_adx = adx;
                        s->pending_ady = ady;
                        s->pending_until_tick = now + 220u;
                    } else {
                        s->want_cast = 0;
                        s->want_cast_since = 0;
                        s->desired_skill_id = 0;
                    }
                } else {
                    s->want_cast = 0;
                    s->want_cast_since = 0;
                    s->desired_skill_id = 0;
                }
                if (s->job != 10 && adx <= prof.atk_max_x && ady <= prof.atk_max_y && best_z <= 95 &&
                    (now - s->last_atk_tick) >= 280 &&
                    (!s->want_cast || (now - s->want_cast_since) >= 220u)) {
                    s->combat_mode = UAP_COMBAT_ATK_WEAVE;
                    s->atk_weave_until = now + 620u;
                    if (adx >= 4) {
                        ((uap_vtbl_set_dir_fn)vt[0x02C0 / sizeof(void *)])(ch, (dx >= 0) ? 1 : 0);
                    }
                    uap_clear_keys(s);
                    s->move_dir_x = 0;
                    s->move_dir_y = 0;
                    s->want_cast = 0;
                    s->want_cast_since = 0;
                    did_basic_atk = 1;
                    uap_start_standing_attack(ch);
                    uap_press_key(s, UAP_VKEY_ATTACK);
                    s->last_atk_tick = now;
                    if (s->log_budget > 0) {
                        s->log_budget--;
                        uap_log("uap: basic_atk pslot=%d ch=%p dist=(%d,%d)\n", s->party_slot, ch, dx, dy);
                    }
                }
            }
        }
    } else {
        s->want_cast = 0;
        s->want_cast_since = 0;
        s->want_backstep = 0;
        // Room cleared: follow LocalPlayer tightly toward portals and next rooms.
        int dx = lpx - ax;
        int dy = lpy - ay;
        log_dx = dx;
        log_dy = dy;
        int adx = uap_iabs(dx);
        int ady = uap_iabs(dy);
        if (adx + ady > 550) {
            int tx = lpx + ((ax < lpx) ? -45 : 45);
            int ty = lpy;
            uap_has_nearby_walkable(ch, tx, lpy, &tx, &ty);
            ((uap_vtbl_set_pos_fn)vt[0x01C0 / sizeof(void *)])(ch, tx, ty, 0);
            s->last_pos_x = tx;
            s->last_pos_y = ty;
            s->stuck_since_tick = 0;
            s->progress_since_tick = 0;
            s->progress_best_dist = 0;
            s->avoid_until_tick = 0;
            s->move_dir_x = 0;
            s->move_dir_y = 0;
            uap_clear_keys(s);
            uap_flush_cinput(s);
            return;
        }
        if (adx > 160) {
            ((uap_vtbl_set_int_fn)vt[0x1808 / sizeof(void *)])(ch, 1520);
        }
        uap_steer_towards(s, ch, ax, ay, lpx + ((s->party_slot & 1) ? -38 : 38), lpy, 32, 58, 12, 24);
    }

    // Stuck-detection & obstacle avoidance for both enemy-chase and follow-player movement.
    if (!cast_ok && !did_basic_atk) {
        if (s->move_dir_x != 0 || s->move_dir_y != 0) {
            int moved_x = ax - s->last_pos_x;
            int moved_y = ay - s->last_pos_y;
            if (moved_x < 0) moved_x = -moved_x;
            if (moved_y < 0) moved_y = -moved_y;
            int moved = moved_x + moved_y;
            int cur_dist = ((log_dx < 0) ? -log_dx : log_dx) + ((log_dy < 0) ? -log_dy : log_dy);
            if (s->progress_since_tick == 0 || cur_dist + 24 < s->progress_best_dist) {
                s->progress_best_dist = cur_dist;
                s->progress_since_tick = now;
            }
            if (s->stuck_since_tick == 0 || moved >= 8) {
                s->last_pos_x = ax;
                s->last_pos_y = ay;
                s->stuck_since_tick = now;
            }
            if ((now - s->stuck_since_tick) >= 1400 || (now - s->progress_since_tick) >= 2200) {
                int pref_tx = (best != NULL) ? (best_x + ((ax < best_x) ? -70 : 70)) : lpx;
                int pref_ty = (best != NULL) ? best_y : lpy;
                int tx = lpx, ty = lpy;
                if (!uap_has_nearby_walkable(ch, pref_tx, pref_ty, &tx, &ty)) {
                    tx = lpx;
                    ty = lpy;
                }
                ((uap_vtbl_set_pos_fn)vt[0x01C0 / sizeof(void *)])(ch, tx, ty, 0);
                s->last_pos_x = tx;
                s->last_pos_y = ty;
                s->stuck_since_tick = now;
                s->progress_since_tick = 0;
                s->progress_best_dist = 0;
                s->avoid_until_tick = 0;
                s->move_dir_x = 0;
                s->move_dir_y = 0;
                uap_clear_keys(s);
                ax = tx;
                ay = ty;
                if (s->log_budget > 0) {
                    s->log_budget--;
                    uap_log("uap: unstuck_tp pslot=%d to=(%d,%d) enemy=%p\n", s->party_slot, tx, ty, best);
                }
            } else if ((now - s->stuck_since_tick) >= 450 &&
                       (s->avoid_until_tick == 0 || (int)(now - s->avoid_until_tick) >= 0)) {
                if (s->move_dir_x != 0) {
                    s->avoid_dir_x = 0;
                    if (log_dy > 0) {
                        s->avoid_dir_y = 1;
                    } else if (log_dy < 0) {
                        s->avoid_dir_y = -1;
                    } else {
                        s->avoid_dir_y = (s->avoid_dir_y <= 0) ? 1 : -1;
                    }
                } else {
                    s->avoid_dir_x = (log_dx >= 0) ? 1 : -1;
                    s->avoid_dir_y = 0;
                }
                s->avoid_until_tick = now + 700;
            }
            if (s->avoid_until_tick != 0 && (int)(s->avoid_until_tick - now) > 0) {
                uap_clear_keys(s);
                if (s->avoid_dir_x != 0) {
                    uap_press_key(s, (s->avoid_dir_x > 0) ? UAP_VKEY_RIGHT : UAP_VKEY_LEFT);
                }
                if (s->avoid_dir_y != 0) {
                    uap_press_key(s, (s->avoid_dir_y > 0) ? UAP_VKEY_DOWN : UAP_VKEY_UP);
                }
            }
        } else {
            s->stuck_since_tick = 0;
            s->progress_since_tick = 0;
            s->progress_best_dist = 0;
            s->avoid_until_tick = 0;
            s->last_pos_x = ax;
            s->last_pos_y = ay;
        }
    }

    uap_flush_cinput(s);

    if (s->tick_log_budget > 0 && (now - s->last_tick_log) >= 350) {
        s->last_tick_log = now;
        s->tick_log_budget--;
        int inpcnt = 0;
        if (s->cinput != NULL) {
            BYTE *b = *(BYTE **)((BYTE *)s->cinput + 0x28);
            BYTE *e = *(BYTE **)((BYTE *)s->cinput + 0x30);
            if (b != NULL && e >= b) {
                inpcnt = (int)((e - b) / 0x18);
            }
        }
        int cmx = 0, cmy = 0;
        uap_read_can_move_flags(ch, &cmx, &cmy);
        int dirx = ((uap_vtbl_get_dir_fn)vt[0x1CE0 / sizeof(void *)])(ch, 0);
        int diry = ((uap_vtbl_get_dir_fn)vt[0x1CE0 / sizeof(void *)])(ch, 1);
        int ms = uap_decrypt_read((const BYTE *)ch + 0x58F0);
        int sx = uap_decrypt_read((const BYTE *)ch + 0x5888);
        int sy = uap_decrypt_read((const BYTE *)ch + 0x5890);
        int aspd = ((uap_vtbl_get_stat_fn)vt[0x1800 / sizeof(void *)])(ch, 2);
        uap_log("uap: tick pslot=%d st=%d pos=(%d,%d) enemy=%p dist=(%d,%d) vk=%d ic=%d cm=(%d,%d) dir=(%d,%d) ms=%d sx=%d sy=%d aspd=%d cast=%d\n",
                s->party_slot, state, ax, ay, best, log_dx, log_dy, s->vkey_count, inpcnt, cmx, cmy, dirx, diry, ms, sx, sy, aspd, cast_ok);
    }
}

static int pvp_diag_map0_level(void *pmgr, int sid)
{
    if (pmgr == NULL) {
        return -1;
    }
    const BYTE *head = *(const BYTE *const *)((const BYTE *)pmgr + 0x50);
    if (head == NULL) {
        return -1;
    }
    const BYTE *node = *(const BYTE *const *)(head + 0x08);
    for (int steps = 0; steps < 64 && node != NULL && node != head && node[0x19] == 0; steps++) {
        int key = *(const int *)(node + 0x20);
        if (sid == key) {
            return *(const int *)(node + 0x30);
        }
        node = (sid < key) ? *(const BYTE *const *)(node + 0x00)
                           : *(const BYTE *const *)(node + 0x10);
    }
    return -1;
}

static void pvp_diag_tick(void *ch)
{
    __try {
        if (ch == NULL || g_uap_exe == NULL) {
            return;
        }
        int scene = uap_get_scene_type();
        void *gw = ((uap_get_game_mgr_fn)(g_uap_exe + UAP_FN_GET_GAME_MGR_RVA))();
        int ch_type = gw ? *(int *)((BYTE *)gw + 0x1078) : -1;
        int is_arena_town = (scene == 1 && ch_type == 8);
        if (scene != 4 && !is_arena_town) {
            if (g_pvp_diag_last_scene == 4) {
                g_pvp_diag_last_scene = scene;
                InterlockedExchange(&g_pvp_diag_tick_logs, 0);
                InterlockedExchange(&g_pvp_diag_cmd_match_logs, 0);
                InterlockedExchange(&g_pvp_diag_use_logs, 0);
                InterlockedExchange(&g_pvp_diag_cmd_calls, 0);
            }
            return;
        }
        void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
        if (ch != lp) {
            return;
        }
        DWORD now = GetTickCount();
        if (is_arena_town) {
            if (g_pvp_diag_town_tick != 0 && (now - g_pvp_diag_town_tick) < 3000u) {
                return;
            }
            if (InterlockedIncrement(&g_pvp_diag_town_logs) > 3) {
                return;
            }
            g_pvp_diag_town_tick = now;
        } else {
            if (g_pvp_diag_last_scene == 4 && (now - g_pvp_diag_last_tick) < 2000u) {
                return;
            }
            if (InterlockedIncrement(&g_pvp_diag_tick_logs) > 6) {
                return;
            }
            g_pvp_diag_last_scene = 4;
            g_pvp_diag_last_tick = now;
        }

        void *pvp_stage = (scene == 4 && gw != NULL) ? *(void **)((BYTE *)gw + 0x110) : NULL;
        int pvp_st = (scene == 4 && pvp_stage != NULL) ? *(int *)((BYTE *)pvp_stage + 0xB0) : -1;
        int active_tree = *(int *)((BYTE *)ch + 0x13700);
        int n1221 = *(int *)(g_uap_exe + 0x9476598);
        void *pmgr = ((void *(__fastcall *)(void))(g_uap_exe + 0x265A120))();
        void *pmgr_pvp_sm = pmgr ? *(void **)((BYTE *)pmgr + 0x08) : NULL;
        void *pmgr_sav_sm = pmgr ? *(void **)((BYTE *)pmgr + 0x10) : NULL;
        __int64 map0_sz = pmgr ? *(__int64 *)((BYTE *)pmgr + 0x58) : -1;
        __int64 map1_sz = pmgr ? *(__int64 *)((BYTE *)pmgr + 0x70) : -1;
        int g1 = (int)((unsigned char (__fastcall *)(void *))(g_uap_exe + 0x3CBC510))(ch);
        void *g2_obj = ((void *(__fastcall *)(void))(g_uap_exe + 0x27F74F0))();
        int g2 = g2_obj ? (int)((unsigned char (__fastcall *)(void *))(g_uap_exe + 0x27F7880))(g2_obj) : -1;
        void *g4_obj = ((void *(__fastcall *)(void))(g_uap_exe + 0x0AB3B70))();
        int g4 = g4_obj ? (int)((unsigned char (__fastcall *)(void *))(g_uap_exe + 0x0AB47D0))(g4_obj) : -1;

        int f13f63 = (int)((BYTE *)ch)[0x13F63];
        void **vt = *(void ***)ch;
        void *sm = ((uap_vtbl_get_ptr_fn)vt[0x2068 / sizeof(void *)])(ch);
        unsigned int sm_lock = sm ? *(unsigned int *)((BYTE *)sm + 0x20) : 0xFFFFFFFFu;

        int vec_len = 0;
        int nonempty = 0;
        int sample_sids[6] = { 0, 0, 0, 0, 0, 0 };
        int sample_slots[6] = { -1, -1, -1, -1, -1, -1 };
        int sample_cnt = 0;
        if (sm != NULL) {
            const short *vec_begin = *(const short **)((BYTE *)sm + 0xB0);
            const short *vec_end = *(const short **)((BYTE *)sm + 0xB8);
            if (vec_begin != NULL && vec_end >= vec_begin) {
                __int64 raw_len = vec_end - vec_begin;
                if (raw_len > 4096) raw_len = 4096;
                vec_len = (int)raw_len;
                for (int i = 0; i < vec_len; i++) {
                    short slot = vec_begin[i];
                    if (slot >= 0) {
                        nonempty++;
                        if (slot <= 13 && sample_cnt < 6) {
                            sample_sids[sample_cnt] = i;
                            sample_slots[sample_cnt] = (int)slot;
                            sample_cnt++;
                        }
                    }
                }
            }
        }
        if (sample_cnt == 0) {
            static const int fallback_sids[5] = { 20, 58, 282, 287, 292 };
            for (int i = 0; i < 5; i++) {
                sample_sids[i] = fallback_sids[i];
                sample_slots[i] = -1;
            }
            sample_cnt = 5;
        }

        uap_log("pvp-diag: scene=%d chType=%d tree=%d n1221=%d gates=(%d,%d,%d) pmgr=(%p psm=%p ssm=%p m0=%lld m1=%lld) stage=%p(st=%d) ch=%p(13f63=%d) sm=%p(lock=0x%X slots=%d)\n",
                scene, ch_type, active_tree, n1221, g1, g2, g4,
                pmgr, pmgr_pvp_sm, pmgr_sav_sm, (long long)map0_sz, (long long)map1_sz,
                pvp_stage, pvp_st, ch, f13f63, sm, sm_lock, nonempty);

        uap_vtbl_get_skill_fn fn_get_sk = (uap_vtbl_get_skill_fn)vt[0x1DB0 / sizeof(void *)];
        uap_skill_get_lv_fn fn_get_lv = (uap_skill_get_lv_fn)(g_uap_exe + UAP_FN_SKILL_GET_LV_RVA);

        for (int i = 0; i < sample_cnt; i++) {
            int sid = sample_sids[i];
            int slot = sample_slots[i];
            void *sk = fn_get_sk(ch, sid, 1);
            int t0_lv = -1, t1_lv = -1, ac_lv = -1;
            if (sid >= 0 && sid < 512) {
                void *sk_t0 = *(void **)((BYTE *)ch + 0xB700 + sid * 0x20 + 0x18);
                void *sk_t1 = *(void **)((BYTE *)ch + 0xF700 + sid * 0x20 + 0x18);
                void *sk_ac = *(void **)((BYTE *)ch + 0x7700 + sid * 0x20 + 0x18);
                t0_lv = sk_t0 ? uap_decrypt_read((const BYTE *)sk_t0 + 0x1B70) : -1;
                t1_lv = sk_t1 ? uap_decrypt_read((const BYTE *)sk_t1 + 0x1B70) : -1;
                ac_lv = sk_ac ? uap_decrypt_read((const BYTE *)sk_ac + 0x1B70) : -1;
            }
            int m0_lv = pvp_diag_map0_level(pmgr, sid);
            if (sk == NULL) {
                uap_log("pvp-diag:  sid=%d slot=%d sk=NULL arrLv=(t0=%d,t1=%d,ac=%d) map0Lv=%d\n",
                        sid, slot, t0_lv, t1_lv, ac_lv, m0_lv);
            } else {
                int lv0 = fn_get_lv(sk, 0);
                int lv1 = fn_get_lv(sk, 1);
                int raw0 = uap_decrypt_read((const BYTE *)sk + 0x1B70);
                int raw1 = uap_decrypt_read((const BYTE *)sk + 0x1B78);
                uap_log("pvp-diag:  sid=%d slot=%d sk=%p getLv=(%d,%d) raw=(%d,%d) arrLv=(t0=%d,t1=%d,ac=%d) map0Lv=%d\n",
                        sid, slot, sk, lv0, lv1, raw0, raw1, t0_lv, t1_lv, ac_lv, m0_lv);
            }
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        uap_log("pvp-diag: SEH exception code=0x%08lX\n", (unsigned long)GetExceptionCode());
    }
}

// Arena Practice Mode UI hygiene (DFO.exe v2.24.0.124 verified RVAs)
#define PVP_GLOBAL_UIMGR_RVA       0x9788E00
#define PVP_FN_IS_WIN_VISIBLE_RVA  0x47EF890
#define PVP_FN_SHOW_WIN_RVA        0x47F6D80
#define PVP_FN_HIDE_WIN_RVA        0x47FF3C0
#define PVP_FN_STAGE_ON_LEAVE_RVA     0x4DF6020
#define PVP_FN_SM_SWITCH_TREE_RVA     0x3EF6B30
#define PVP_FN_SM_UNREG_ALL_CMD_RVA   0x3EF7850
#define PVP_FN_SM_GET_OWNER_RVA       0x3EF8650
#define PVP_FN_SM_REG_ALL_CMD_RVA     0x3EF8FA0
#define PVP_FN_SKILL_REG_CMD_RVA      0x3ECB880
#define PVP_FN_SKILL_CAN_CUST_CMD_RVA 0x3EE8140
#define PVP_FN_WEAK_PTR_GET_RVA       0x4F2B2B0
#define PVP_WIN_ARENA_LOBBY        0x3A
#define PVP_WIN_PRACTICE           0x261

typedef unsigned char (__fastcall *pvp_is_win_visible_fn)(void *ui_mgr, int win_id);
typedef void (__fastcall *pvp_show_win_fn)(void *ui_mgr, int win_id, int a3, int a4);
typedef void (__fastcall *pvp_hide_win_fn)(void *ui_mgr, int win_id, int a3, int a4);
typedef unsigned char (__fastcall *pvp_stage_on_leave_fn)(void *stage);
typedef void (__fastcall *pvp_sm_switch_tree_fn)(void *sm, int tree);
typedef void (__fastcall *pvp_sm_unreg_all_cmd_fn)(void *sm, int tree);
typedef void *(__fastcall *pvp_sm_get_owner_fn)(void *sm);
typedef void (__fastcall *pvp_sm_reg_all_cmd_fn)(void *sm, int tree);
typedef void (__fastcall *pvp_skill_reg_cmd_fn)(void *skill, void *cmd_checker, BYTE high_prio);
typedef BYTE (__fastcall *pvp_skill_can_cust_cmd_fn)(void *skill);
typedef void *(__fastcall *pvp_weak_ptr_get_fn)(void *weak_slot);

static volatile LONG g_pvp_hid_lobby_3a = 0;
static volatile LONG g_pvp_cmd_prio_logs = 0;
static pvp_stage_on_leave_fn g_pvp_orig_stage_on_leave = NULL;
static pvp_sm_switch_tree_fn g_pvp_orig_sm_switch_tree = NULL;
static pvp_sm_reg_all_cmd_fn g_pvp_orig_sm_reg_all_cmds = NULL;

static int pvp_sm_is_local_player(void *sm)
{
    if (g_uap_exe == NULL || sm == NULL) {
        return 0;
    }
    __try {
        pvp_sm_get_owner_fn fn_get_owner = (pvp_sm_get_owner_fn)(g_uap_exe + PVP_FN_SM_GET_OWNER_RVA);
        uap_get_local_plr_fn fn_get_lp   = (uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA);
        void *lp = fn_get_lp();
        return (lp != NULL && fn_get_owner(sm) == lp) ? 1 : 0;
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
}

static void rebuild_sm_commands_priority(void *sm, int tree)
{
    if (g_uap_exe == NULL || sm == NULL || (tree != 0 && tree != 1)) {
        return;
    }
    __try {
        pvp_sm_get_owner_fn      fn_get_owner = (pvp_sm_get_owner_fn)(g_uap_exe + PVP_FN_SM_GET_OWNER_RVA);
        uap_get_local_plr_fn     fn_get_lp    = (uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA);
        pvp_sm_unreg_all_cmd_fn  fn_unreg_all = (pvp_sm_unreg_all_cmd_fn)(g_uap_exe + PVP_FN_SM_UNREG_ALL_CMD_RVA);
        pvp_weak_ptr_get_fn      fn_weak_get  = (pvp_weak_ptr_get_fn)(g_uap_exe + PVP_FN_WEAK_PTR_GET_RVA);
        pvp_skill_can_cust_cmd_fn fn_can_cust = (pvp_skill_can_cust_cmd_fn)(g_uap_exe + PVP_FN_SKILL_CAN_CUST_CMD_RVA);
        pvp_skill_reg_cmd_fn     fn_reg_cmd   = (pvp_skill_reg_cmd_fn)(g_uap_exe + PVP_FN_SKILL_REG_CMD_RVA);

        void *lp = fn_get_lp();
        if (lp == NULL || fn_get_owner(sm) != lp) {
            return;
        }
        void *cmd_checker = *(void **)((BYTE *)sm + 0x130);
        if (cmd_checker == NULL) {
            return;
        }
        BYTE *active_begin = *(BYTE **)((BYTE *)sm + 0x90);
        BYTE *active_end   = *(BYTE **)((BYTE *)sm + 0x98);
        if (active_begin == NULL || active_end < active_begin) {
            return;
        }
        __int64 active_cnt = (active_end - active_begin) / 0x20;
        BYTE *tree_begin = *(BYTE **)((BYTE *)sm + 0xD0 + (size_t)tree * 0x20);
        BYTE *tree_end   = *(BYTE **)((BYTE *)sm + 0xD8 + (size_t)tree * 0x20);
        if (tree_begin == NULL || tree_end < tree_begin) {
            return;
        }
        __int64 tree_cnt = (tree_end - tree_begin) / 0x20;
        __int64 n = (active_cnt < tree_cnt) ? active_cnt : tree_cnt;
        if (n > 1024) {
            n = 1024;
        }
        if (n <= 0) {
            return;
        }

        // Unregister both trees' alive skill commands without touching non-skill
        // CUserChar commands (such as dash) in CCommandChecker::m_commands.
        BYTE *t0_begin = *(BYTE **)((BYTE *)sm + 0xD0);
        BYTE *t0_end   = *(BYTE **)((BYTE *)sm + 0xD8);
        if (t0_begin != NULL && t0_end >= t0_begin && (t0_end - t0_begin) / 0x20 >= active_cnt) {
            fn_unreg_all(sm, 0);
        }
        BYTE *t1_begin = *(BYTE **)((BYTE *)sm + 0xF0);
        BYTE *t1_end   = *(BYTE **)((BYTE *)sm + 0xF8);
        if (t1_begin != NULL && t1_end >= t1_begin && (t1_end - t1_begin) / 0x20 >= active_cnt) {
            fn_unreg_all(sm, 1);
        }

        int cust_cnt = 0;
        int noncust_cnt = 0;
        // Pass 1: reverse slot order + high_prio=1 puts all customizable primary skills
        // ahead of equal-length non-customizable contextual skills and any leaked Level=0
        // commands, while preserving forward slot order among primary skills.
        for (int i = (int)n - 1; i >= 0; i--) {
            void *raw = fn_weak_get(tree_begin + (size_t)i * 0x20);
            if (raw == NULL || (uintptr_t)raw <= 0x10) {
                continue;
            }
            void *sk = (BYTE *)raw - 0x10;
            if (fn_can_cust(sk)) {
                fn_reg_cmd(sk, cmd_checker, 1);
                cust_cnt++;
            }
        }
        // Pass 2: forward slot order + high_prio=0 appends non-customizable contextual skills.
        for (int i = 0; i < (int)n; i++) {
            void *raw = fn_weak_get(tree_begin + (size_t)i * 0x20);
            if (raw == NULL || (uintptr_t)raw <= 0x10) {
                continue;
            }
            void *sk = (BYTE *)raw - 0x10;
            if (!fn_can_cust(sk)) {
                fn_reg_cmd(sk, cmd_checker, 0);
                noncust_cnt++;
            }
        }
        if (InterlockedIncrement(&g_pvp_cmd_prio_logs) <= 8) {
            uap_log("pvp-cmd-prio: rebuild sm=%p tree=%d cust=%d noncust=%d\n",
                    sm, tree, cust_cnt, noncust_cnt);
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        uap_log("pvp-cmd-prio: SEH exception code=0x%08lX\n", (unsigned long)GetExceptionCode());
    }
}

static void __fastcall hook_pvp_sm_switch_tree(void *sm, int tree)
{
    g_pvp_orig_sm_switch_tree(sm, tree);
    rebuild_sm_commands_priority(sm, tree);
}

static void __fastcall hook_pvp_sm_reg_all_cmds(void *sm, int tree)
{
    if (g_uap_exe != NULL && sm != NULL && (tree == 0 || tree == 1) && pvp_sm_is_local_player(sm)) {
        rebuild_sm_commands_priority(sm, tree);
        return;
    }
    g_pvp_orig_sm_reg_all_cmds(sm, tree);
}

static void pvp_practice_ui_tick(void *ch)
{
    __try {
        if (ch == NULL || g_uap_exe == NULL) {
            return;
        }
        void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
        if (ch != lp) {
            return;
        }
        void *ui_mgr = *(void **)(g_uap_exe + PVP_GLOBAL_UIMGR_RVA);
        if (ui_mgr == NULL) {
            return;
        }
        pvp_is_win_visible_fn fn_vis  = (pvp_is_win_visible_fn)(g_uap_exe + PVP_FN_IS_WIN_VISIBLE_RVA);
        pvp_show_win_fn       fn_show = (pvp_show_win_fn)(g_uap_exe + PVP_FN_SHOW_WIN_RVA);
        pvp_hide_win_fn       fn_hide = (pvp_hide_win_fn)(g_uap_exe + PVP_FN_HIDE_WIN_RVA);

        int scene = uap_get_scene_type();
        void *gw = ((uap_get_game_mgr_fn)(g_uap_exe + UAP_FN_GET_GAME_MGR_RVA))();
        int ch_type = gw ? *(int *)((BYTE *)gw + 0x1078) : -1;

        if (scene == 4) {
            if (fn_vis(ui_mgr, PVP_WIN_ARENA_LOBBY)) {
                fn_hide(ui_mgr, PVP_WIN_ARENA_LOBBY, -1, 0);
                InterlockedExchange(&g_pvp_hid_lobby_3a, 1);
                uap_log("pvp-practice-ui: hid lobby 0x3A in PvPStage\n");
            }
        } else if (scene == 1 && ch_type == 8) {
            if (fn_vis(ui_mgr, PVP_WIN_PRACTICE)) {
                fn_hide(ui_mgr, PVP_WIN_PRACTICE, -1, 0);
            }
            if (InterlockedExchange(&g_pvp_hid_lobby_3a, 0) != 0) {
                if (!fn_vis(ui_mgr, PVP_WIN_ARENA_LOBBY)) {
                    fn_show(ui_mgr, PVP_WIN_ARENA_LOBBY, 0, 0);
                    uap_log("pvp-practice-ui: restored lobby 0x3A in Arena town\n");
                }
            }
        } else {
            InterlockedExchange(&g_pvp_hid_lobby_3a, 0);
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

static unsigned char __fastcall hook_pvp_stage_on_leave(void *stage)
{
    __try {
        if (g_uap_exe != NULL) {
            void *ui_mgr = *(void **)(g_uap_exe + PVP_GLOBAL_UIMGR_RVA);
            if (ui_mgr != NULL) {
                pvp_is_win_visible_fn fn_vis  = (pvp_is_win_visible_fn)(g_uap_exe + PVP_FN_IS_WIN_VISIBLE_RVA);
                pvp_hide_win_fn       fn_hide = (pvp_hide_win_fn)(g_uap_exe + PVP_FN_HIDE_WIN_RVA);
                if (fn_vis(ui_mgr, PVP_WIN_PRACTICE)) {
                    fn_hide(ui_mgr, PVP_WIN_PRACTICE, -1, 0);
                }
            }
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
    return g_pvp_orig_stage_on_leave(stage);
}

static void __fastcall hook_uap_charac_proc(void *ch)
{
    if (g_uap_in_dungeon && ch != NULL) {
        int idx = uap_find_slot_by_ch(ch);
        if (idx >= 0) {
            int scene = uap_get_scene_type();
            if (scene == 3) {
                __try {
                    uap_ai_tick(&g_uap_slots[idx], ch);
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    if (InterlockedIncrement(&g_uap_seh_logs) <= 12) {
                        uap_log("uap: ai_tick SEH exception pslot=%d code=0x%08lX\n",
                                g_uap_slots[idx].party_slot, (unsigned long)GetExceptionCode());
                    }
                }
            } else if (scene == 1) {
                uap_reset_all_slots(0);
            }
        }
    }
    pvp_practice_ui_tick(ch);
    pvp_diag_tick(ch);
    g_uap_orig_charac_proc(ch);
}

static unsigned char __fastcall hook_uap_party_is_all_synced(void *party, int max_retries)
{
    if (party == NULL) {
        return 1;
    }
    int ai_count = 0;
    int human_count = 0;
    int ai_mask = 0;
    __try {
        void *local_pm = uap_get_local_pm();
        uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
        for (int pslot = 0; pslot < 4; pslot++) {
            void *pm = fn_get(party, pslot);
            if (pm == NULL || pm == local_pm) {
                continue;
            }
            if (uap_pm_is_ai(pm)) {
                ai_mask |= (1 << pslot);
                ai_count++;
            } else {
                human_count++;
            }
        }
        if (ai_count == 0) {
            return g_uap_orig_party_sync(party, max_retries);
        }
        int my_slot = ((uap_party_my_slot_fn)(g_uap_exe + UAP_FN_PARTY_MY_SLOT_RVA))(party);
        if (my_slot >= 0 && my_slot < 8) {
            int sc = *(int *)((BYTE *)party + my_slot * 8 + 0x240);
            int mp = *(int *)((BYTE *)party + my_slot * 8 + 0x244);
            for (int pslot = 0; pslot < 4; pslot++) {
                if ((ai_mask & (1 << pslot)) != 0) {
                    ((BYTE *)party)[0x218 + pslot] = 0;
                    *(int *)((BYTE *)party + 0x220 + pslot * 4) = 0;
                    if (sc != 0 && pslot != my_slot) {
                        *(int *)((BYTE *)party + pslot * 8 + 0x240) = sc;
                        *(int *)((BYTE *)party + pslot * 8 + 0x244) = mp;
                    }
                }
            }
        }
        if (human_count == 0) {
            *(int *)((BYTE *)party + 0x2A0) = 0;
            return 1;
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
    return g_uap_orig_party_sync(party, max_retries);
}

static void uap_sync_cinematic_party(void *cm)
{
    if (cm == NULL || g_uap_exe == NULL) {
        return;
    }
    __try {
        void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
        if (party == NULL) {
            return;
        }
        int my_slot = ((uap_party_my_slot_fn)(g_uap_exe + UAP_FN_PARTY_MY_SLOT_RVA))(party);
        if (my_slot < 0 || my_slot >= 8) {
            return;
        }
        void *local_pm = uap_get_local_pm();
        uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
        int ai_mask = 0;
        int ai_peers = 0;
        int human_peers = 0;
        for (int pslot = 0; pslot < 8; pslot++) {
            void *pm = fn_get(party, pslot);
            if (pm == NULL || pm == local_pm || pslot == my_slot) {
                continue;
            }
            if (uap_pm_is_ai(pm)) {
                ai_mask |= (1 << pslot);
                ai_peers++;
            } else {
                human_peers++;
            }
        }
        if (ai_peers == 0) {
            return;
        }
        BYTE my_skip = ((BYTE *)cm)[0x48 + my_slot];
        int my_step = *(int *)((BYTE *)cm + 0x58 + my_slot * 4);
        int my_flag = *(int *)((BYTE *)cm + 0x9DBC + my_slot * 4);
        if (human_peers == 0 && my_skip == 0) {
            void *cur_cin = *(void **)((BYTE *)cm + 0x40);
            if (cur_cin != NULL && ((BYTE *)cur_cin)[0x6C] == 1 && ((BYTE *)cur_cin)[0x6D] == 0) {
                if ((GetAsyncKeyState(VK_ESCAPE) & 0x8000) != 0) {
                    HWND fg = GetForegroundWindow();
                    DWORD fg_pid = 0;
                    if (fg != NULL) {
                        GetWindowThreadProcessId(fg, &fg_pid);
                    }
                    if (fg_pid == GetCurrentProcessId()) {
                        ((BYTE *)cm)[0x48 + my_slot] = 1;
                        my_skip = 1;
                    }
                }
            }
        }
        for (int pslot = 0; pslot < 8; pslot++) {
            if ((ai_mask & (1 << pslot)) == 0) {
                continue;
            }
            if (my_skip != 0) {
                ((BYTE *)cm)[0x48 + pslot] = 1;
            }
            int *ai_step = (int *)((BYTE *)cm + 0x58 + pslot * 4);
            if (*ai_step < my_step) {
                *ai_step = my_step;
            }
            int *ai_flag = (int *)((BYTE *)cm + 0x9DBC + pslot * 4);
            if (*ai_flag != my_flag) {
                *ai_flag = my_flag;
            }
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

static void __fastcall hook_uap_cinematic_update(void *cm)
{
    uap_sync_cinematic_party(cm);
    g_uap_orig_cinematic_upd(cm);
}

static unsigned char __fastcall hook_uap_cinematic_all_synced(void *cm)
{
    uap_sync_cinematic_party(cm);
    return g_uap_orig_cinematic_sync(cm);
}

static __int64 __fastcall hook_uap_noti9(__int64 a1, __int64 a2, __int64 a3, __int64 a4)
{
    __int64 ret = g_uap_orig_noti9(a1, a2, a3, a4);
    __try {
        int scene = uap_get_scene_type();
        void *party = *(void **)(g_uap_exe + UAP_GLOBAL_PARTY_RVA);
        void *local_pm = uap_get_local_pm();
        int has_ai = 0;
        if (party != NULL && local_pm != NULL) {
            uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
            for (int i = 0; i < 4; i++) {
                void *pm = fn_get(party, i);
                if (pm != NULL && pm != local_pm && uap_pm_is_ai(pm)) {
                    has_ai = 1;
                    break;
                }
            }
        }
        if (!has_ai || local_pm == NULL || scene == 1) {
            uap_reset_all_slots(0);
        } else if (scene == 3) {
            // Resync surviving AI party_slot indices inside g_uap_slots if CParty changed mid-dungeon.
            uap_party_get_mem_fn fn_get = (uap_party_get_mem_fn)(g_uap_exe + UAP_FN_PARTY_GET_MEM_RVA);
            uap_pm_get_charac_fn fn_ch = (uap_pm_get_charac_fn)(g_uap_exe + UAP_FN_PM_GET_CHARAC_RVA);
            for (int k = 0; k < UAP_MAX_SLOTS; k++) {
                if (!g_uap_slots[k].active || g_uap_slots[k].pm == NULL) {
                    continue;
                }
                int new_slot = -1;
                void *new_ch = NULL;
                for (int i = 0; i < 4; i++) {
                    void *pm = fn_get(party, i);
                    if (pm != NULL && pm == g_uap_slots[k].pm && uap_pm_is_ai(pm)) {
                        new_slot = i;
                        new_ch = fn_ch(pm);
                        break;
                    }
                }
                if (new_slot < 0) {
                    g_uap_slots[k].active = 0;
                    g_uap_slots[k].ch = NULL;
                    g_uap_slots[k].pm = NULL;
                    uap_clear_keys(&g_uap_slots[k]);
                } else {
                    g_uap_slots[k].party_slot = new_slot;
                    if (new_ch != NULL) {
                        g_uap_slots[k].ch = new_ch;
                    }
                }
            }
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
    return ret;
}

static void __fastcall hook_uap_set_cast_substate(void *ch, int substate, void *target)
{
    if (g_uap_in_dungeon && ch != NULL && substate == 2 && uap_is_dungeon_ai(ch)) {
        __try {
            void *lp = ((uap_get_local_plr_fn)(g_uap_exe + UAP_FN_GET_LOCAL_PLR_RVA))();
            void *chosen = ch;
            int sidx = uap_find_slot_by_ch(ch);
            if (lp != NULL) {
                void **lpvt = *(void ***)lp;
                int lp_dead = (int)((uap_vtbl_is_dead_fn)lpvt[0x0990 / sizeof(void *)])(lp);
                __int64 lp_hp = ((uap_vtbl_get_hp_fn)lpvt[0x0AF0 / sizeof(void *)])(lp);
                if (!lp_dead && lp_hp > 0) {
                    chosen = lp;
                    if (sidx >= 0) {
                        int bidx = uap_is_buff_sid(&g_uap_slots[sidx], g_uap_slots[sidx].busy_last_sid);
                        if (bidx >= 0 && (g_uap_slots[sidx].buffs[bidx].flags & UAP_BUFF_FLAG_HEAL)) {
                            __int64 lp_max_hp = ((uap_vtbl_get_hp_fn)lpvt[0x0AF8 / sizeof(void *)])(lp);
                            void **chvt = *(void ***)ch;
                            __int64 ch_hp = ((uap_vtbl_get_hp_fn)chvt[0x0AF0 / sizeof(void *)])(ch);
                            __int64 ch_max_hp = ((uap_vtbl_get_hp_fn)chvt[0x0AF8 / sizeof(void *)])(ch);
                            __int64 lp_pct = (lp_max_hp > 0) ? (lp_hp * 100 / lp_max_hp) : 100;
                            __int64 ch_pct = (ch_max_hp > 0) ? (ch_hp * 100 / ch_max_hp) : 100;
                            if (lp_pct >= 85 && ch_pct < 75) {
                                chosen = ch;
                            }
                        }
                    }
                }
            }
            if (InterlockedIncrement(&g_uap_buff_target_logs) <= 24) {
                uap_log("uap: buff_target pslot=%d sid=%d sub=2->1 chosen=%p lp=%p\n",
                        (sidx >= 0) ? g_uap_slots[sidx].party_slot : -1,
                        (sidx >= 0) ? g_uap_slots[sidx].busy_last_sid : 0,
                        chosen, lp);
            }
            g_uap_orig_set_cast_substate(ch, 1, chosen);
            return;
        } __except (EXCEPTION_EXECUTE_HANDLER) {
        }
    }
    g_uap_orig_set_cast_substate(ch, substate, target);
}

static void __fastcall hook_uap_udp_send_dispatch(void *udp, unsigned char reliable, int target_slot, void *sender_obj, int flags)
{
    if (g_uap_in_dungeon && udp != NULL && target_slot == -1) {
        unsigned short op = 0;
        BYTE scope = 0;
        __try {
            op = *(unsigned short *)((BYTE *)udp + 0x69);
            scope = ((BYTE *)udp)[0x68];
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            op = 0;
            scope = 0;
        }
        if (op == 0x001A && scope == 2) {
            int saved_mask = 0;
            int saved_val[8] = {0};
            __try {
                int *states = (int *)((BYTE *)udp + 0x10A0F4);
                for (int sl = 0; sl < 8; sl++) {
                    if (uap_is_ai_party_slot(sl)) {
                        int st = states[sl];
                        if (st != 0 && st != 3) {
                            saved_val[sl] = st;
                            saved_mask |= (1 << sl);
                            states[sl] = 0;
                            if (InterlockedIncrement(&g_uap_udp_fix_logs) <= 16) {
                                uap_log("uap: udp_0x1a_unblock slot=%d old_st=%d sender=%p\n", sl, st, sender_obj);
                            }
                        }
                    }
                }
            } __except (EXCEPTION_EXECUTE_HANDLER) {
                saved_mask = 0;
            }
            g_uap_orig_udp_send_dispatch(udp, reliable, target_slot, sender_obj, flags);
            if (saved_mask != 0) {
                __try {
                    int *states = (int *)((BYTE *)udp + 0x10A0F4);
                    for (int sl = 0; sl < 8; sl++) {
                        if (saved_mask & (1 << sl)) {
                            states[sl] = saved_val[sl];
                        }
                    }
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                }
            }
            return;
        }
    }
    g_uap_orig_udp_send_dispatch(udp, reliable, target_slot, sender_obj, flags);
}

static void install_ai_party_hooks(void)
{
    if (InterlockedCompareExchange(&g_uap_installed, 1, 0) != 0) {
        return;
    }
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    g_uap_exe = (BYTE *)exe;
    memset(g_uap_slots, 0, sizeof(g_uap_slots));

    // Verified exact prologues from DFO_unpacked.exe (US v2.24.0.124)
    static const BYTE exp_is_ctrl[14] = {
        0x40,0x53,0x48,0x83,0xEC,0x20,0x48,0x8B,0xD9,0xE8,0x32,0xDD,0x1E,0x00
    };
    static const BYTE exp_plr_ctrl[16] = {
        0x40,0x53,0x48,0x83,0xEC,0x20,0x80,0xB9,0x9C,0x49,0x01,0x00,0x00,0x48,0x8B,0xD9
    };
    static const BYTE exp_obj_ctrl[14] = {
        0x40,0x57,0x48,0x83,0xEC,0x20,0x48,0x8B,0xF9,0xE8,0xF2,0xED,0xFF,0xFF
    };
    static const BYTE exp_add_party[21] = {
        0x40,0x55,0x53,0x56,0x57,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57,
        0x48,0x8D,0xAC,0x24,0x58,0xFD,0xFF,0xFF
    };
    static const BYTE exp_proc[19] = {
        0x48,0x8B,0xC4,0x55,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57,
        0x48,0x8D,0xA8,0xD8,0xF5,0xFF,0xFF
    };
    static const BYTE exp_noti9[12] = {
        0x48,0x8B,0xC4,0x55,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57
    };
    static const BYTE exp_party_sync[22] = {
        0x48,0x89,0x5C,0x24,0x18,0x48,0x89,0x6C,0x24,0x20,0x56,0x57,
        0x41,0x55,0x41,0x56,0x41,0x57,0x48,0x83,0xEC,0x20
    };
    static const BYTE exp_cin_upd[20] = {
        0x48,0x89,0x5C,0x24,0x10,0x48,0x89,0x6C,0x24,0x18,
        0x48,0x89,0x74,0x24,0x20,0x57,0x48,0x83,0xEC,0x30
    };
    static const BYTE exp_cin_sync[20] = {
        0x48,0x89,0x5C,0x24,0x08,0x48,0x89,0x6C,0x24,0x10,
        0x48,0x89,0x74,0x24,0x18,0x48,0x89,0x7C,0x24,0x20
    };

    BYTE *p_ctrl     = g_uap_exe + UAP_FN_IS_MY_CONTROL_RVA;
    BYTE *p_plr_ctrl = g_uap_exe + UAP_FN_PLR_IS_MY_CTRL_RVA;
    BYTE *p_obj_ctrl = g_uap_exe + UAP_FN_OBJ_IS_MY_CTRL_RVA;
    BYTE *p_add      = g_uap_exe + UAP_FN_ADD_PARTY_USERS_RVA;
    BYTE *p_proc     = g_uap_exe + UAP_FN_CHARAC_PROC_RVA;
    BYTE *p_n9       = g_uap_exe + UAP_FN_NOTI9_HANDLER_RVA;
    BYTE *p_sync     = g_uap_exe + UAP_FN_PARTY_IS_SYNCED_RVA;
    BYTE *p_cin_upd  = g_uap_exe + UAP_FN_CINEMATIC_UPD_RVA;
    BYTE *p_cin_sync = g_uap_exe + UAP_FN_CINEMATIC_SYNC_RVA;

    if (!is_rva_in_exe_image(exe, UAP_FN_IS_MY_CONTROL_RVA, sizeof(exp_is_ctrl)) ||
        !is_rva_in_exe_image(exe, UAP_FN_PLR_IS_MY_CTRL_RVA, sizeof(exp_plr_ctrl)) ||
        !is_rva_in_exe_image(exe, UAP_FN_OBJ_IS_MY_CTRL_RVA, sizeof(exp_obj_ctrl)) ||
        !is_rva_in_exe_image(exe, UAP_FN_ADD_PARTY_USERS_RVA, sizeof(exp_add_party)) ||
        !is_rva_in_exe_image(exe, UAP_FN_CHARAC_PROC_RVA, sizeof(exp_proc)) ||
        !is_rva_in_exe_image(exe, UAP_FN_NOTI9_HANDLER_RVA, sizeof(exp_noti9)) ||
        !is_rva_in_exe_image(exe, UAP_FN_PARTY_IS_SYNCED_RVA, sizeof(exp_party_sync)) ||
        !is_rva_in_exe_image(exe, UAP_FN_CINEMATIC_UPD_RVA, sizeof(exp_cin_upd)) ||
        !is_rva_in_exe_image(exe, UAP_FN_CINEMATIC_SYNC_RVA, sizeof(exp_cin_sync))) {
        uap_log("uap: image bounds check failed\n");
        return;
    }
    if (memcmp(p_ctrl,     exp_is_ctrl,    sizeof(exp_is_ctrl)) != 0 ||
        memcmp(p_plr_ctrl, exp_plr_ctrl,   sizeof(exp_plr_ctrl)) != 0 ||
        memcmp(p_obj_ctrl, exp_obj_ctrl,   sizeof(exp_obj_ctrl)) != 0 ||
        memcmp(p_add,      exp_add_party,  sizeof(exp_add_party)) != 0 ||
        memcmp(p_proc,     exp_proc,       sizeof(exp_proc)) != 0 ||
        memcmp(p_n9,       exp_noti9,      sizeof(exp_noti9)) != 0 ||
        memcmp(p_sync,     exp_party_sync, sizeof(exp_party_sync)) != 0) {
        uap_log("uap: prologue mismatch, hooks skipped\n");
        return;
    }

    // NOTE: CUserCharac::IsMyControl (0x3D10880) and CObject::IsMyControl (0x3BC19D0)
    // both have RIP-relative calls at +9, so patch direct jumps (NO trampolines).
    g_uap_orig_plr_is_ctrl     = (uap_plr_is_my_ctrl_fn)pf_trampoline(p_plr_ctrl, sizeof(exp_plr_ctrl));
    g_uap_orig_add_party_users = (uap_add_party_users_fn)pf_trampoline(p_add, sizeof(exp_add_party));
    g_uap_orig_charac_proc     = (uap_charac_proc_fn)pf_trampoline(p_proc, sizeof(exp_proc));
    g_uap_orig_noti9           = (uap_noti9_fn)pf_trampoline(p_n9, sizeof(exp_noti9));
    g_uap_orig_party_sync      = (uap_party_is_synced_fn)pf_trampoline(p_sync, sizeof(exp_party_sync));
    if (!g_uap_orig_plr_is_ctrl || !g_uap_orig_add_party_users || !g_uap_orig_charac_proc || !g_uap_orig_noti9 || !g_uap_orig_party_sync) {
        uap_log("uap: trampoline alloc failed\n");
        return;
    }

    int ok = pf_patch_jmp(p_ctrl,     (void *)hook_uap_is_my_control,       sizeof(exp_is_ctrl)) &&
             pf_patch_jmp(p_plr_ctrl, (void *)hook_uap_plr_is_my_control,   sizeof(exp_plr_ctrl)) &&
             pf_patch_jmp(p_obj_ctrl, (void *)hook_uap_obj_is_my_control,   sizeof(exp_obj_ctrl)) &&
             pf_patch_jmp(p_add,      (void *)hook_uap_add_party_users,     sizeof(exp_add_party)) &&
             pf_patch_jmp(p_proc,     (void *)hook_uap_charac_proc,         sizeof(exp_proc)) &&
             pf_patch_jmp(p_n9,       (void *)hook_uap_noti9,               sizeof(exp_noti9)) &&
             pf_patch_jmp(p_sync,     (void *)hook_uap_party_is_all_synced, sizeof(exp_party_sync));

    int cin_ok = 0;
    if (memcmp(p_cin_upd, exp_cin_upd, sizeof(exp_cin_upd)) == 0 &&
        memcmp(p_cin_sync, exp_cin_sync, sizeof(exp_cin_sync)) == 0) {
        g_uap_orig_cinematic_upd  = (uap_cinematic_upd_fn)pf_trampoline(p_cin_upd, sizeof(exp_cin_upd));
        g_uap_orig_cinematic_sync = (uap_cinematic_sync_fn)pf_trampoline(p_cin_sync, sizeof(exp_cin_sync));
        if (g_uap_orig_cinematic_upd && g_uap_orig_cinematic_sync) {
            cin_ok = pf_patch_jmp(p_cin_upd,  (void *)hook_uap_cinematic_update,     sizeof(exp_cin_upd)) &&
                     pf_patch_jmp(p_cin_sync, (void *)hook_uap_cinematic_all_synced, sizeof(exp_cin_sync));
        }
    }
    static const BYTE exp_get_sm[20] = {
        0x48,0x83,0xEC,0x38,0x48,0xC7,0x44,0x24,0x20,0xFE,0xFF,0xFF,0xFF,
        0x48,0x8B,0x81,0x48,0x45,0x01,0x00
    };
    static const BYTE exp_sm_check_cmd[20] = {
        0x89,0x54,0x24,0x10,0x55,0x56,0x57,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57,
        0x48,0x8D,0x6C,0x24,0xE1
    };
    static const BYTE exp_use_skill[21] = {
        0x48,0x8B,0xC4,0x55,0x56,0x57,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57,
        0x48,0x8D,0xA8,0x68,0xFA,0xFF,0xFF
    };
    BYTE *p_get_sm  = g_uap_exe + UAP_FN_GET_SM_RVA;
    BYTE *p_sm_cmd  = g_uap_exe + UAP_FN_SM_USE_SKILL_RVA;
    BYTE *p_use_sk  = g_uap_exe + UAP_FN_USE_SKILL_RVA;
    int sk_ok = 0;
    if (is_rva_in_exe_image(exe, UAP_FN_GET_SM_RVA, sizeof(exp_get_sm)) &&
        is_rva_in_exe_image(exe, UAP_FN_SM_USE_SKILL_RVA, sizeof(exp_sm_check_cmd)) &&
        is_rva_in_exe_image(exe, UAP_FN_USE_SKILL_RVA, sizeof(exp_use_skill)) &&
        memcmp(p_get_sm, exp_get_sm, sizeof(exp_get_sm)) == 0 &&
        memcmp(p_sm_cmd, exp_sm_check_cmd, sizeof(exp_sm_check_cmd)) == 0 &&
        memcmp(p_use_sk, exp_use_skill, sizeof(exp_use_skill)) == 0) {
        g_uap_orig_get_sm       = (uap_get_sm_fn)pf_trampoline(p_get_sm, sizeof(exp_get_sm));
        g_uap_orig_sm_check_cmd = (uap_sm_use_skill_fn)pf_trampoline(p_sm_cmd, sizeof(exp_sm_check_cmd));
        g_uap_orig_use_skill    = (uap_vtbl_use_skill_fn)pf_trampoline(p_use_sk, sizeof(exp_use_skill));
        if (g_uap_orig_get_sm && g_uap_orig_sm_check_cmd && g_uap_orig_use_skill) {
            sk_ok = pf_patch_jmp(p_get_sm, (void *)hook_uap_get_sm,       sizeof(exp_get_sm)) &&
                    pf_patch_jmp(p_sm_cmd, (void *)hook_uap_sm_check_cmd, sizeof(exp_sm_check_cmd)) &&
                    pf_patch_jmp(p_use_sk, (void *)hook_uap_use_skill,    sizeof(exp_use_skill));
        }
    }
    static const BYTE exp_skill_end_gate[20] = {
        0x49,0x8B,0x07,
        0x49,0x8B,0xCF,
        0xFF,0x90,0x90,0x00,0x00,0x00,
        0x84,0xC0,
        0x0F,0x84,0xE6,0x00,0x00,0x00
    };
    BYTE *p_end_gate = g_uap_exe + UAP_PATCH_SKILL_END_RVA;
    int end_ok = 0;
    if (is_rva_in_exe_image(exe, UAP_PATCH_SKILL_END_RVA, sizeof(exp_skill_end_gate)) &&
        memcmp(p_end_gate, exp_skill_end_gate, sizeof(exp_skill_end_gate)) == 0) {
        DWORD old_prot = 0;
        if (VirtualProtect(p_end_gate + 14, 6, PAGE_EXECUTE_READWRITE, &old_prot)) {
            memset(p_end_gate + 14, 0x90, 6);
            FlushInstructionCache(GetCurrentProcess(), p_end_gate + 14, 6);
            VirtualProtect(p_end_gate + 14, 6, old_prot, &old_prot);
            end_ok = 1;
        }
    }
    static const BYTE exp_pvp_leave[26] = {
        0x48,0x89,0x5C,0x24,0x08,0x48,0x89,0x6C,0x24,0x10,
        0x48,0x89,0x74,0x24,0x18,0x48,0x89,0x7C,0x24,0x20,
        0x41,0x56,0x48,0x83,0xEC,0x20
    };
    BYTE *p_pvp_leave = g_uap_exe + PVP_FN_STAGE_ON_LEAVE_RVA;
    int pvp_leave_ok = 0;
    if (is_rva_in_exe_image(exe, PVP_FN_STAGE_ON_LEAVE_RVA, sizeof(exp_pvp_leave)) &&
        memcmp(p_pvp_leave, exp_pvp_leave, sizeof(exp_pvp_leave)) == 0) {
        g_pvp_orig_stage_on_leave = (pvp_stage_on_leave_fn)pf_trampoline(p_pvp_leave, sizeof(exp_pvp_leave));
        if (g_pvp_orig_stage_on_leave != NULL) {
            pvp_leave_ok = pf_patch_jmp(p_pvp_leave, (void *)hook_pvp_stage_on_leave, sizeof(exp_pvp_leave));
        }
    }
    static const BYTE exp_set_cast_substate[20] = {
        0x48,0x8B,0xC4,0x89,0x50,0x10,0x55,0x57,0x41,0x56,
        0x48,0x8B,0xEC,0x48,0x81,0xEC,0x80,0x00,0x00,0x00
    };
    static const BYTE exp_udp_send_dispatch[15] = {
        0x48,0x8B,0xC4,0x4C,0x89,0x48,0x20,0x88,0x50,0x10,
        0x55,0x56,0x57,0x41,0x54
    };
    BYTE *p_cast_sub = g_uap_exe + UAP_FN_SET_CAST_SUBSTATE_RVA;
    BYTE *p_udp_send = g_uap_exe + UAP_FN_UDP_SEND_DISPATCH_RVA;
    int cast_sub_ok = 0;
    if (is_rva_in_exe_image(exe, UAP_FN_SET_CAST_SUBSTATE_RVA, sizeof(exp_set_cast_substate)) &&
        memcmp(p_cast_sub, exp_set_cast_substate, sizeof(exp_set_cast_substate)) == 0) {
        g_uap_orig_set_cast_substate = (uap_set_cast_substate_fn)pf_trampoline(p_cast_sub, sizeof(exp_set_cast_substate));
        if (g_uap_orig_set_cast_substate != NULL) {
            cast_sub_ok = pf_patch_jmp(p_cast_sub, (void *)hook_uap_set_cast_substate, sizeof(exp_set_cast_substate));
        }
    }
    int udp_ok = 0;
    if (is_rva_in_exe_image(exe, UAP_FN_UDP_SEND_DISPATCH_RVA, sizeof(exp_udp_send_dispatch)) &&
        memcmp(p_udp_send, exp_udp_send_dispatch, sizeof(exp_udp_send_dispatch)) == 0) {
        g_uap_orig_udp_send_dispatch = (uap_udp_send_dispatch_fn)pf_trampoline(p_udp_send, sizeof(exp_udp_send_dispatch));
        if (g_uap_orig_udp_send_dispatch != NULL) {
            udp_ok = pf_patch_jmp(p_udp_send, (void *)hook_uap_udp_send_dispatch, sizeof(exp_udp_send_dispatch));
        }
    }
    static const BYTE exp_sm_switch_tree[19] = {
        0x40,0x55,0x56,0x57,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57,
        0x48,0x8B,0xEC,0x48,0x83,0xEC,0x60
    };
    static const BYTE exp_sm_reg_all_cmds[17] = {
        0x40,0x53,0x41,0x56,0x41,0x57,0x48,0x83,0xEC,0x20,
        0x4C,0x8B,0xB1,0x98,0x00,0x00,0x00
    };
    BYTE *p_sm_switch = g_uap_exe + PVP_FN_SM_SWITCH_TREE_RVA;
    BYTE *p_sm_regall = g_uap_exe + PVP_FN_SM_REG_ALL_CMD_RVA;
    int sm_cmd_prio_ok = 0;
    if (is_rva_in_exe_image(exe, PVP_FN_SM_SWITCH_TREE_RVA, sizeof(exp_sm_switch_tree)) &&
        is_rva_in_exe_image(exe, PVP_FN_SM_REG_ALL_CMD_RVA, sizeof(exp_sm_reg_all_cmds)) &&
        memcmp(p_sm_switch, exp_sm_switch_tree, sizeof(exp_sm_switch_tree)) == 0 &&
        memcmp(p_sm_regall, exp_sm_reg_all_cmds, sizeof(exp_sm_reg_all_cmds)) == 0) {
        g_pvp_orig_sm_switch_tree  = (pvp_sm_switch_tree_fn)pf_trampoline(p_sm_switch, sizeof(exp_sm_switch_tree));
        g_pvp_orig_sm_reg_all_cmds = (pvp_sm_reg_all_cmd_fn)pf_trampoline(p_sm_regall, sizeof(exp_sm_reg_all_cmds));
        if (g_pvp_orig_sm_switch_tree != NULL && g_pvp_orig_sm_reg_all_cmds != NULL) {
            sm_cmd_prio_ok =
                pf_patch_jmp(p_sm_switch, (void *)hook_pvp_sm_switch_tree, sizeof(exp_sm_switch_tree)) &&
                pf_patch_jmp(p_sm_regall, (void *)hook_pvp_sm_reg_all_cmds, sizeof(exp_sm_reg_all_cmds));
        }
    }
    uap_log("uap: player-identity party AI hooks installed ok=%d cin=%d sk=%d end=%d pvp_leave=%d cast_sub_ok=%d udp_ok=%d sm_cmd_prio=%d\n",
            ok, cin_ok, sk_ok, end_ok, pvp_leave_ok, cast_sub_ok, udp_ok, sm_cmd_prio_ok);
}

#include "ngs_plugin_host.inc"

BOOL WINAPI DllMain(HINSTANCE inst, DWORD reason, LPVOID reserved)
{
    (void)reserved;
    if (reason == DLL_PROCESS_ATTACH) {
        g_stub_module = (HMODULE)inst;
        ensure_init();
        // 可通过 ngs_stub.ini 的 hooks=0 禁用全部 API 钩子（用于二分排障）
        int hooks_on = 1;
        int locale_hooks_on = 0;
        int fast_channel_select = 1;
        int skip_server_select = 0;
        int ime_fix = 1;
        int net_isolate_on = 1;
        int panelfill_on = 0;
        {
            FILE *f = plugin_open_ini_file();
            if (f != NULL) {
                char line[256];
                while (fgets(line, sizeof(line), f) != NULL) {
                    int v = 0;
                    if (sscanf(line, "hooks=%d", &v) == 1) {
                        hooks_on = v;
                    }
                    if (sscanf(line, "locale_hooks=%d", &v) == 1) {
                        locale_hooks_on = v;
                    }
                    if (sscanf(line, "fast_channel_select=%d", &v) == 1) {
                        fast_channel_select = v;
                    }
                    if (sscanf(line, "skip_server_select=%d", &v) == 1) {
                        skip_server_select = v;
                    }
                    if (sscanf(line, "ime_fix=%d", &v) == 1) {
                        ime_fix = v;
                    }
                    if (sscanf(line, "net_isolate=%d", &v) == 1) {
                        net_isolate_on = v;
                    }
                    if (sscanf(line, "panelfill=%d", &v) == 1) {
                        panelfill_on = v;
                    }
                    if (sscanf(line, "plugins_enabled=%d", &v) == 1) {
                        g_plugins_enabled = v;
                    }
                    if (strncmp(line, "plugins_dir=", 12) == 0) {
                        char *val = line + 12;
                        while (*val == ' ' || *val == '\t') val++;
                        size_t len = strlen(val);
                        while (len > 0 && (val[len - 1] == '\r' || val[len - 1] == '\n' ||
                                           val[len - 1] == ' ' || val[len - 1] == '\t')) {
                            val[--len] = 0;
                        }
                        if (len > 0 && len < sizeof(g_plugins_dir_cfg)) {
                            memcpy(g_plugins_dir_cfg, val, len + 1);
                        }
                    }
                }
                fclose(f);
            }
        }
        if (hooks_on) {
            if (locale_hooks_on) {
                install_locale_hooks();
            }
            if (net_isolate_on) {
                install_net_isolation_hooks();
            }
            install_jmp_hook("user32.dll", "MessageBoxW", (void *)hook_MessageBoxW);
            install_jmp_hook("user32.dll", "MessageBoxA", (void *)hook_MessageBoxA);
            // File-access swapping detours are legacy diagnostic hooks with
            // cross-thread races. They are not needed for game startup.
            install_window_guard();
            install_ods_hook();
        }
        InterlockedExchange(&g_ime_fix_on, ime_fix ? 1 : 0);
        patch_game_startup_checks(fast_channel_select, skip_server_select, ime_fix);
        if (panelfill_on) {
            install_panel_fill();
        }
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "=== ngs_stub attached pid=%lu GetACP=%lu hooks=%d locale=%d net_isolate=%d fast_ch=%d skip_srv=%d ime_fix=%d plugins=%d(%s) ===\n",
                    GetCurrentProcessId(), GetACP(), hooks_on, locale_hooks_on, net_isolate_on, fast_channel_select, skip_server_select, ime_fix, g_plugins_enabled, g_plugins_dir_cfg);
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
        DisableThreadLibraryCalls(inst);
    } else if (reason == DLL_PROCESS_DETACH) {
        if (g_ldr_cookie != NULL && g_pfn_LdrUnregisterDllNotification != NULL) {
            g_pfn_LdrUnregisterDllNotification(g_ldr_cookie);
            g_ldr_cookie = NULL;
        }
        plugin_host_shutdown();
        if (g_log != NULL) {
            EnterCriticalSection(&g_cs);
            fprintf(g_log, "=== ngs_stub detached pid=%lu ===\n", GetCurrentProcessId());
            fflush(g_log);
            LeaveCriticalSection(&g_cs);
        }
    }
    return TRUE;
}
