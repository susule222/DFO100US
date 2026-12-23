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
typedef HIMC (WINAPI *pfn_ImmGetContext)(HWND);
typedef BOOL (WINAPI *pfn_ImmReleaseContext)(HWND, HIMC);
typedef LONG (WINAPI *pfn_ImmGetCompositionStringW)(HIMC, DWORD, LPVOID, DWORD);
typedef BOOL (WINAPI *pfn_ImmSetCompositionWindow)(HIMC, LPCOMPOSITIONFORM);
typedef BOOL (WINAPI *pfn_ImmSetCandidateWindow)(HIMC, LPCANDIDATEFORM);

static volatile LONG g_ime_fix_on = 1;
static volatile LONG g_ime_api_ready = 0;
static pfn_ImmGetContext g_pImmGetContext = NULL;
static pfn_ImmReleaseContext g_pImmReleaseContext = NULL;
static pfn_ImmGetCompositionStringW g_pImmGetCompositionStringW = NULL;
static pfn_ImmSetCompositionWindow g_pImmSetCompositionWindow = NULL;
static pfn_ImmSetCandidateWindow g_pImmSetCandidateWindow = NULL;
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
            if (w != 0) {
                l |= (LPARAM)ISC_SHOWUIALL;
            }
            return DefWindowProcW(hwnd, msg, w, l);
        case WM_IME_NOTIFY:
            return DefWindowProcW(hwnd, msg, w, l);
        case WM_IME_STARTCOMPOSITION:
            g_ime_composing = 1;
            ime_position_windows(hwnd);
            return DefWindowProcW(hwnd, msg, w, l);
        case WM_IME_COMPOSITION:
            ime_position_windows(hwnd);
            if ((l & (LPARAM)GCS_RESULTSTR) != 0) {
                ime_commit_result_string(hwnd);
                return DefWindowProcW(hwnd, msg, w, l & ~(LPARAM)GCS_RESULTSTR);
            }
            return DefWindowProcW(hwnd, msg, w, l);
        case WM_IME_ENDCOMPOSITION:
            g_ime_composing = 0;
            return DefWindowProcW(hwnd, msg, w, l);
        case WM_IME_CHAR:
            if (w >= 0x20 && g_wp_original != NULL) {
                g_wp_original(hwnd, WM_CHAR, w, 1);
            }
            return 0;
        case WM_KEYDOWN:
        case WM_KEYUP:
            if (w == VK_PROCESSKEY) {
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

static void *pf_trampoline(BYTE *p, int nbytes);
static int pf_patch_jmp(BYTE *p, void *hook, int nbytes);
static void install_ai_party_hooks(void);

static void patch_game_startup_checks(int fast_channel_select, int skip_server_select, int ime_fix)
{
    // US100 NGS 初始化成功判定：0x4EC40B7 的 je 0x4EC40E1 -> jmp，
    // 强制 init-OK 包装函数返回成功（等价于跳过 NGS 失败退出路径）。
    static const BYTE ngs_expected[] = { 0x74, 0x28 };
    static const BYTE ngs_replacement[] = { 0xEB, 0x28 };
    patch_game_bytes(0x4EC40B7, ngs_expected, ngs_replacement, 2);

    patch_ev500_soul_anvil_ui();
    patch_ev802_blitz_pass_select();
    patch_level_gap_chat_dedup();
    patch_equip_sell_price_fallback();
    patch_weapon_auto_unequip_guard();
    patch_partset_null_guard();
    patch_crash_diagnostics();
    patch_channel_utf8_mb2wc();
    patch_global_hp_hooks();
    patch_dynamic_apc_spawn();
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

// ---- Party AI companion visual/name/level cloning + native Squad Loading/HUD UI ----
// Keeps g_pSquadManager->m_bActive == 0 so none of the 76 non-UI Squad callers alter
// dungeon rules, drops, coins, or clear screens. Only returns true/shim/live AI to
// the verified Loading Screen & top-left Party HUD return addresses.
#define AIP_MAX_SLOTS              3
#define AIP_EQUIP_SLOTS            38
#define AIP_ENTITY_BASE            40001

#define AIP_GLOBAL_PARTY_RVA       0x9788DA0
#define AIP_GLOBAL_LOCAL_PARTY_RVA 0x9788D80

#define AIP_FN_IS_SQUAD_ACTIVE_RVA 0x119F450
#define AIP_FN_GET_SQUAD_AI_RVA    0x119E9A0
#define AIP_FN_NOTI9_HANDLER_RVA   0x3500D60
#define AIP_FN_SPAWN_AI_RVA        0x3B62190
#define AIP_FN_AI_ON_SPAWNED_RVA   0x393ABF0
#define AIP_FN_AI_DTOR_RVA         0xCCD170

#define AIP_FN_PARTY_GET_MEM_RVA   0x3F18070
#define AIP_FN_LOCAL_GET_MEM_RVA   0x3F11700
#define AIP_FN_PM_GET_CHARAC_RVA   0x3F04EB0
#define AIP_FN_PM_SET_CHARAC_RVA   0x3F0AC20
#define AIP_FN_PM_SET_NAME_RVA     0x3F0BF70
#define AIP_FN_PM_GET_PORTRAIT_RVA 0x3F03330
#define AIP_FN_PM_CTOR_RVA         0x3EFD8A0
#define AIP_FN_GAME_ALLOC_RVA      0x4F15B30
#define AIP_FN_SET_WSTR_RVA        0x4F176C0
#define AIP_FN_DECRYPT_INT_RVA     0x4F1F2A0
#define AIP_FN_ENCRYPT_INT_RVA     0x4F1F570
#define AIP_FN_GET_JOB_RVA         0x3D005C0
#define AIP_FN_CREATE_ITEM_RVA     0x400B460
#define AIP_FN_AI_SET_LEVEL_RVA     0x3CA8420
#define AIP_FN_AI_INIT_PM_RVA       0x3CA7520
#define AIP_FN_GET_LOCAL_PLAYER_RVA 0x3EFE5C0
#define AIP_FN_AI_SEARCH_TARGET_RVA 0x3E92200
#define AIP_FN_AI_IS_MY_CONTROL_RVA 0x3CA1900
#define AIP_FN_AI_LOAD_SCRIPT_RVA   0x3CA8630
#define AIP_FN_OBJ_SET_PHASES_RVA   0x3D9B270
#define AIP_FN_AI_PROCESS_AI_RVA    0x3CA3270
#define AIP_FN_AI_CTRL_RESET_TIMERS_RVA 0x3E90C70
#define AIP_FN_AI_CTRL_GET_TARGET_RVA   0x3E87160
#define AIP_FN_SKILL_GET_MAX_LEVEL_RVA  0x3EDE1B0
#define AIP_FN_SKILL_SET_LEVEL_RVA      0x3EF0C00
#define AIP_FN_GET_OBJ_MGR_ROOT_RVA     0x352BBE0
#define AIP_FN_GET_ROOM_OBJ_LIST_RVA    0x352BE50
#define AIP_FN_OBJ_LIST_COUNT_RVA       0x3E012D0
#define AIP_FN_OBJ_LIST_AT_RVA          0x3E011D0
#define AIP_FN_OBJ_IS_ENEMY_RVA         0x3D8CB30
#define AIP_FN_OBJ_IS_ATTACKING_RVA     0x3D8C600
#define AIP_FN_OBJ_GET_POS_X_RVA        0x3BBFDF0
#define AIP_FN_OBJ_GET_POS_Y_RVA        0x3BBFEB0
#define AIP_FN_OBJ_GET_DIR_RVA          0x3BC0000
#define AIP_FN_AI_TRY_START_KS_RVA      0x3CA6F60
#define AIP_FN_KS_IS_ON_COOLDOWN_RVA    0x3E80360
#define AIP_FN_SM_GET_SKILL_RVA         0x3EF8C80
#define AIP_FN_SM_GET_EFF_SKILL_RVA     0x3EF8B80
#define AIP_FN_SKILL_GET_ENC_ID_RVA     0x3EE2860
#define AIP_FN_SKILL_IS_USABLE_RVA      0x3EE8790
#define AIP_FN_SKILL_IS_ON_CD_RVA       0x3ED9AB0
#define AIP_FN_SM_QUEUE_SKILL_RVA       0x3EFCCD0
#define AIP_FN_TIMER_ELAPSED_RVA        0x4F2A130
#define AIP_FN_MAP_CONTAINS_OBJ_RVA     0x3E086E0
#define AIP_FN_AI_ON_CHANGE_ROOM_RVA    0x3CA4DA0
#define AIP_FN_TIMER_IS_EXPIRED_RVA     0x4F2A2F0
#define AIP_FN_TIMER_RESET_RVA          0x4F2A3D0
#define AIP_FN_TIMER_SET_EN_RVA         0x4F2A4B0
#define AIP_FN_TIMER_START_RVA          0x4F2A650

#define AIP_SKILL_QUICK_REBOUND         46
#define AIP_SKILL_BACKSTEP              169
#define AIP_STATE_STAND                 0
#define AIP_STATE_DAMAGE                3
#define AIP_STATE_DOWN                  4
#define AIP_STATE_DIE                   5
#define AIP_STATE_JUMP                  6
#define AIP_STATE_ATTACK                8
#define AIP_STATE_HOLD                  12
#define AIP_STATE_MOVE                  14
#define AIP_STATE_QUICK_STAND           18
#define AIP_MAX_DEF_STREAMS             8
#define AIP_MAX_OFF_STREAMS             64

typedef struct {
    int item_id;
    int reinforce;
    int slot_override;
} aip_item_snap_t;

typedef struct {
    int valid;
    wchar_t name[64];
    int level;
    int actor_id;
    int grow_type;
    int second_grow_type;
    aip_item_snap_t items[AIP_EQUIP_SLOTS];
} aip_member_snap_t;

typedef struct {
    void **vtbl;
    int slot;
} aip_loading_shim_t;

typedef unsigned char (__fastcall *aip_is_squad_fn)(void *mgr);
typedef void *(__fastcall *aip_get_squad_ai_fn)(void *mgr, int slot);
typedef __int64 (__fastcall *aip_noti9_fn)(__int64 a1, __int64 a2, __int64 a3, __int64 a4);
typedef unsigned char (__fastcall *aip_spawn_ai_fn)(void *dungeon, void *desc, int srcIdx, void *r9, void *arg5, void *arg6);
typedef void (__fastcall *aip_on_spawned_fn)(void *ai, void *dungeon);
typedef void *(__fastcall *aip_ai_dtor_fn)(void *ai, unsigned int flags);

typedef void *(__fastcall *aip_party_get_mem_fn)(void *party, int slot);
typedef void *(__fastcall *aip_local_get_mem_fn)(void *holder);
typedef void *(__fastcall *aip_pm_get_charac_fn)(void *pm);
typedef void (__fastcall *aip_pm_set_charac_fn)(void *pm, void *ch);
typedef void (__fastcall *aip_pm_set_name_fn)(void *pm, const void *wstrObj);
typedef void (__fastcall *aip_pm_get_portrait_fn)(void *pm, int flag);
typedef void *(__fastcall *aip_pm_ctor_fn)(void *mem, int job);
typedef void *(__fastcall *aip_game_alloc_fn)(size_t sz);
typedef void *(__fastcall *aip_set_wstr_fn)(void *wstrObj, const wchar_t *src);
typedef void (__fastcall *aip_decrypt_int_fn)(const void *enc, int *outVal);
typedef void (__fastcall *aip_encrypt_int_fn)(const int *inVal, void *enc);
typedef int (__fastcall *aip_get_job_fn)(void *ch);
typedef void *(__fastcall *aip_create_item_fn)(int itemId, void *srcOpt, unsigned char flag, int arg4);
typedef void (__fastcall *aip_ai_set_level_fn)(void *ai, int level);
typedef void (__fastcall *aip_ai_init_pm_fn)(void *ai);
typedef void *(__fastcall *aip_get_local_player_fn)(void);
typedef void (__fastcall *aip_search_target_fn)(void *ai_ctrl);
typedef void (__fastcall *aip_vtbl_set_master_fn)(void *ai, void *master);
typedef unsigned char (__fastcall *aip_is_my_control_fn)(void *ai);
typedef void (__fastcall *aip_load_ai_script_fn)(void *ai, unsigned char bNoAI, unsigned char arg3, unsigned char arg4);
typedef void (__fastcall *aip_set_phases_fn)(void *obj, const void *vec);
typedef void (__fastcall *aip_process_ai_fn)(void *ai);
typedef void (__fastcall *aip_ai_ctrl_reset_fn)(void *ai_ctrl);
typedef void *(__fastcall *aip_ai_ctrl_get_target_fn)(void *ai_ctrl);
typedef int (__fastcall *aip_skill_get_max_fn)(void *skill);
typedef void (__fastcall *aip_skill_set_lv_fn)(void *skill, int tab, int level);

typedef void *(__fastcall *aip_get_obj_mgr_root_fn)(void);
typedef void *(__fastcall *aip_get_room_obj_list_fn)(void *root, void *obj);
typedef int (__fastcall *aip_obj_list_count_fn)(void *list);
typedef void *(__fastcall *aip_obj_list_at_fn)(void *list, int idx);
typedef unsigned char (__fastcall *aip_obj_is_enemy_fn)(void *obj, void *other);
typedef unsigned char (__fastcall *aip_obj_is_attacking_fn)(void *obj);
typedef int (__fastcall *aip_obj_get_pos_fn)(void *obj);
typedef unsigned char (__fastcall *aip_obj_get_dir_fn)(void *obj);
typedef unsigned char (__fastcall *aip_ai_try_start_ks_fn)(void *ai, int streamIdx);
typedef unsigned char (__fastcall *aip_ks_is_on_cd_fn)(void *ks);
typedef void *(__fastcall *aip_sm_get_skill_fn)(void *skillMgr, int skillId);
typedef const BYTE *(__fastcall *aip_skill_get_enc_id_fn)(void *skill);
typedef unsigned char (__fastcall *aip_skill_is_usable_fn)(void *skill, void *ch, unsigned char flag);
typedef unsigned char (__fastcall *aip_skill_is_on_cd_fn)(void *skill);
typedef void (__fastcall *aip_sm_queue_skill_fn)(void *skillMgr, int skillId);
typedef DWORD (__fastcall *aip_timer_elapsed_fn)(void *timer);
typedef unsigned char (__fastcall *aip_map_contains_obj_fn)(void *map, void *obj);
typedef void (__fastcall *aip_ai_on_change_room_fn)(void *ai, unsigned char flag);
typedef unsigned char (__fastcall *aip_timer_is_expired_fn)(void *timer);
typedef void (__fastcall *aip_timer_reset_fn)(void *timer);
typedef void (__fastcall *aip_timer_set_en_fn)(void *timer, unsigned char en);
typedef void (__fastcall *aip_timer_start_fn)(void *timer, int dur, int startOff);
typedef void (__fastcall *aip_vtbl_set_hp_fn)(void *obj, __int64 hp, int reason, unsigned char flag);
typedef int (__fastcall *aip_vtbl_get_team_fn)(void *obj);
typedef unsigned char (__fastcall *aip_vtbl_is_dead_fn)(void *obj);

typedef void *(__fastcall *aip_vtbl_get_item_fn)(void *ch, int slot);
typedef void *(__fastcall *aip_vtbl_get_enc_fn)(void *obj);
typedef void *(__fastcall *aip_vtbl_equip_fn)(void *ch, void *item, int slotOverride, int flag, int eqSlot);
typedef void (__fastcall *aip_vtbl_del_fn)(void *obj, int flags);
typedef void (__fastcall *aip_vtbl_set_name_fn)(void *ch, const void *wstrObj);
typedef void (__fastcall *aip_vtbl_rebuild_fn)(void *ch, unsigned char flag);
typedef void *(__fastcall *aip_vtbl_get_skill_fn)(void *ai, int skillId, int zero);
typedef void *(__fastcall *aip_vtbl_get_info_fn)(void *ch);
typedef unsigned char (__fastcall *aip_vtbl_is_type_fn)(void *obj, int typeId);
typedef int (__fastcall *aip_vtbl_get_state_fn)(void *obj);
typedef unsigned char (__fastcall *aip_vtbl_is_invinc_fn)(void *obj);
typedef __int64 (__fastcall *aip_vtbl_get_hp_fn)(void *obj);
typedef unsigned char (__fastcall *aip_vtbl_can_atk_fn)(void *obj);
typedef int (__fastcall *aip_vtbl_get_int_fn)(void *obj);
typedef void *(__fastcall *aip_vtbl_get_ptr_fn)(void *obj);
typedef void (__fastcall *aip_vtbl_void_fn)(void *obj);

typedef struct {
    void *ai_ptr;
    int job;
    int ks_count;
    int ks_quick_rebound;
    int ks_backstep;
    int ks_def_idx[AIP_MAX_DEF_STREAMS];
    int ks_def_skill[AIP_MAX_DEF_STREAMS];
    int ks_def_count;
    int ks_off_idx[AIP_MAX_OFF_STREAMS];
    int ks_off_skill[AIP_MAX_OFF_STREAMS];
    int ks_off_count;
    __int64 prev_hp;
    DWORD hurt_until_tick;
    DWORD last_evade_skill_tick;
    DWORD last_qr_tick;
    DWORD evade_move_until_tick;
    int evade_dest_x;
    int evade_dest_y;
    int evade_move_active;
    DWORD last_smart_skill_tick;
    int next_off_cursor;
    int log_budget;
} aip_tactic_state_t;

static aip_tactic_state_t g_aip_tactic[AIP_MAX_SLOTS];

static BYTE *g_aip_exe = NULL;
static volatile LONG g_aip_installed = 0;
static volatile LONG g_aip_ui_active = 0;
static volatile LONG g_aip_snap_count = 0;
static volatile LONG g_aip_spawning_slot = -1;
static LONG g_aip_tick_logs[AIP_MAX_SLOTS];
static LONG g_aip_room_woken[AIP_MAX_SLOTS];

static aip_member_snap_t g_aip_snap[AIP_MAX_SLOTS];
static aip_member_snap_t g_aip_cached_snap[AIP_MAX_SLOTS];
static void *g_aip_live_ai[AIP_MAX_SLOTS];
static void *g_aip_live_dungeon[AIP_MAX_SLOTS];
static void *g_aip_loading_pm[AIP_MAX_SLOTS];
static void *g_aip_cached_pm[AIP_MAX_SLOTS];
static BYTE g_aip_loading_aiscript[AIP_MAX_SLOTS][0x1520];
static void *g_aip_loading_vtbl[0x4B0];
static aip_loading_shim_t g_aip_loading_shim[AIP_MAX_SLOTS];

static aip_noti9_fn g_aip_orig_noti9 = NULL;
static aip_spawn_ai_fn g_aip_orig_spawn = NULL;
static aip_on_spawned_fn g_aip_orig_on_spawned = NULL;
static aip_ai_dtor_fn g_aip_orig_dtor = NULL;
static aip_is_my_control_fn g_aip_orig_is_my_control = NULL;
static aip_process_ai_fn g_aip_orig_process_ai = NULL;

static void *__fastcall aip_shim_get_aiscript(void *self)
{
    aip_loading_shim_t *s = (aip_loading_shim_t *)self;
    if (s == NULL || s->slot < 0 || s->slot >= AIP_MAX_SLOTS) {
        return NULL;
    }
    *(void **)(g_aip_loading_aiscript[s->slot] + 0x1510) = g_aip_loading_pm[s->slot];
    return g_aip_loading_aiscript[s->slot];
}

static void aip_encrypt_write(BYTE *enc, int plain)
{
    aip_encrypt_int_fn fn_enc = (aip_encrypt_int_fn)(g_aip_exe + AIP_FN_ENCRYPT_INT_RVA);
    int v = plain;
    fn_enc(&v, enc);
    *(DWORD *)(enc + 4) = *(DWORD *)enc + (DWORD)v + 0xC4u;
}

static void aip_encrypt_write_float(BYTE *enc, float val)
{
    int bits = 0;
    memcpy(&bits, &val, sizeof(bits));
    aip_encrypt_write(enc, bits);
}

static int aip_decrypt_read(const BYTE *enc)
{
    aip_decrypt_int_fn fn_dec = (aip_decrypt_int_fn)(g_aip_exe + AIP_FN_DECRYPT_INT_RVA);
    int v = 0;
    fn_dec(enc, &v);
    return v;
}

static void aip_log(const char *fmt, ...)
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

static void *aip_get_local_pm(void)
{
    void *holder = *(void **)(g_aip_exe + AIP_GLOBAL_LOCAL_PARTY_RVA);
    if (holder == NULL) {
        return NULL;
    }
    return ((aip_local_get_mem_fn)(g_aip_exe + AIP_FN_LOCAL_GET_MEM_RVA))(holder);
}

// Clears CPartyMember's weak_ptr back to CAICharacter and master pointers so
// ~CAIScript -> ~CPartyMember does not recursively call 0x143B79EC0(dungeon, ai)
// and double-free the CAICharacter on dungeon exit.
static void aip_detach_ai(void *ai)
{
    if (ai == NULL || g_aip_exe == NULL) {
        return;
    }
    __try {
        BYTE *ai_script = *(BYTE **)((BYTE *)ai + 0x17290);
        if (ai_script != NULL) {
            void *pm = *(void **)(ai_script + 0x1510);
            if (pm != NULL) {
                ((aip_pm_set_charac_fn)(g_aip_exe + AIP_FN_PM_SET_CHARAC_RVA))(pm, NULL);
            }
        }
        *(void **)((BYTE *)ai + 0x5A50) = NULL;
        BYTE *ai_ctrl = *(BYTE **)((BYTE *)ai + 0x17660);
        if (ai_ctrl != NULL) {
            *(void **)(ai_ctrl + 0x908) = NULL;
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

static int aip_count_ai_members(void)
{
    int count = 0;
    __try {
        void *party = *(void **)(g_aip_exe + AIP_GLOBAL_PARTY_RVA);
        void *local_pm = aip_get_local_pm();
        if (party == NULL) {
            return 0;
        }
        aip_party_get_mem_fn fn_get = (aip_party_get_mem_fn)(g_aip_exe + AIP_FN_PARTY_GET_MEM_RVA);
        for (int i = 0; i < 4; i++) {
            void *pm = fn_get(party, i);
            if (pm != NULL && pm != local_pm) {
                count++;
            }
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        return 0;
    }
    return count;
}

static int aip_find_cached_slot(const wchar_t *name, int fallback_slot)
{
    if (name != NULL && name[0] != L'\0') {
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_cached_snap[i].valid && g_aip_cached_snap[i].actor_id != 0 &&
                wcscmp(g_aip_cached_snap[i].name, name) == 0) {
                return i;
            }
        }
    }
    if (fallback_slot >= 0 && fallback_slot < AIP_MAX_SLOTS &&
        g_aip_cached_snap[fallback_slot].valid && g_aip_cached_snap[fallback_slot].actor_id != 0) {
        return fallback_slot;
    }
    return -1;
}

static int aip_snapshot_party_members(aip_member_snap_t out_snaps[AIP_MAX_SLOTS], void *out_pms[AIP_MAX_SLOTS])
{
    int count = 0;
    memset(out_snaps, 0, sizeof(aip_member_snap_t) * AIP_MAX_SLOTS);
    memset(out_pms, 0, sizeof(void *) * AIP_MAX_SLOTS);
    __try {
        void *party = *(void **)(g_aip_exe + AIP_GLOBAL_PARTY_RVA);
        void *local_pm = aip_get_local_pm();
        if (party == NULL) {
            return 0;
        }
        aip_party_get_mem_fn fn_get = (aip_party_get_mem_fn)(g_aip_exe + AIP_FN_PARTY_GET_MEM_RVA);
        aip_pm_get_charac_fn fn_pm_ch = (aip_pm_get_charac_fn)(g_aip_exe + AIP_FN_PM_GET_CHARAC_RVA);
        aip_pm_set_charac_fn fn_pm_setch = (aip_pm_set_charac_fn)(g_aip_exe + AIP_FN_PM_SET_CHARAC_RVA);
        aip_pm_get_portrait_fn fn_pm_port = (aip_pm_get_portrait_fn)(g_aip_exe + AIP_FN_PM_GET_PORTRAIT_RVA);
        aip_pm_ctor_fn fn_pm_ctor = (aip_pm_ctor_fn)(g_aip_exe + AIP_FN_PM_CTOR_RVA);
        aip_game_alloc_fn fn_alloc = (aip_game_alloc_fn)(g_aip_exe + AIP_FN_GAME_ALLOC_RVA);
        aip_set_wstr_fn fn_setw = (aip_set_wstr_fn)(g_aip_exe + AIP_FN_SET_WSTR_RVA);
        aip_get_job_fn fn_job = (aip_get_job_fn)(g_aip_exe + AIP_FN_GET_JOB_RVA);

        for (int i = 0; i < 4 && count < AIP_MAX_SLOTS; i++) {
            void *pm = fn_get(party, i);
            if (pm == NULL || pm == local_pm) {
                continue;
            }
            aip_member_snap_t *s = &out_snaps[count];
            s->valid = 1;
            const wchar_t *wname = *(const wchar_t **)((BYTE *)pm + 0xD8);
            if (wname != NULL) {
                wcsncpy(s->name, wname, 63);
                s->name[63] = L'\0';
            }
            s->level = aip_decrypt_read((const BYTE *)pm + 0xD8 + 0x18);
            if (s->level <= 0 || s->level > 200) {
                s->level = 50;
            }
            for (int eq = 0; eq < AIP_EQUIP_SLOTS; eq++) {
                s->items[eq].slot_override = -1;
            }
            void *ch = fn_pm_ch(pm);
            if (ch != NULL) {
                s->actor_id = fn_job(ch);
                void **vt = *(void ***)ch;
                void *info = ((aip_vtbl_get_info_fn)vt[0x1B58 / sizeof(void *)])(ch);
                if (info != NULL) {
                    s->grow_type = *(int *)((BYTE *)info + 0x0C);
                    s->second_grow_type = *(int *)((BYTE *)info + 0x10);
                }
                aip_vtbl_get_item_fn fn_getitem = (aip_vtbl_get_item_fn)vt[0x1378 / sizeof(void *)];
                for (int eq = 0; eq < AIP_EQUIP_SLOTS; eq++) {
                    void *item = fn_getitem(ch, eq);
                    if (item == NULL) {
                        continue;
                    }
                    void **ivt = *(void ***)item;
                    const BYTE *enc_id = (const BYTE *)((aip_vtbl_get_enc_fn)ivt[0x1E8 / sizeof(void *)])(item);
                    if (enc_id != NULL) {
                        int iid = aip_decrypt_read(enc_id);
                        if (iid > 0) {
                            s->items[eq].item_id = iid;
                            const BYTE *enc_reinf = (const BYTE *)((aip_vtbl_get_enc_fn)ivt[0x340 / sizeof(void *)])(item);
                            if (enc_reinf != NULL) {
                                int rv = aip_decrypt_read(enc_reinf);
                                if (rv > 0 && rv < 100) {
                                    s->items[eq].reinforce = rv;
                                }
                            }
                            const BYTE *enc_ov = (const BYTE *)((aip_vtbl_get_enc_fn)ivt[0x368 / sizeof(void *)])(item);
                            if (enc_ov != NULL) {
                                s->items[eq].slot_override = aip_decrypt_read(enc_ov);
                            }
                        }
                    }
                }
                void *lpm = fn_alloc(0xBF8);
                if (lpm != NULL) {
                    lpm = fn_pm_ctor(lpm, s->actor_id);
                    if (lpm != NULL) {
                        if (s->name[0] != L'\0') {
                            fn_setw((BYTE *)lpm + 0xD8, s->name);
                        }
                        aip_encrypt_write((BYTE *)lpm + 0xD8 + 0x18, s->level);
                        fn_pm_setch(lpm, ch);
                        fn_pm_port(lpm, 0);
                        *(float *)((BYTE *)lpm + 0x6FC) = 0.0f;
                        out_pms[count] = lpm;
                    }
                }
                g_aip_cached_snap[count] = *s;
                g_aip_cached_pm[count] = out_pms[count];
            } else {
                int cached = aip_find_cached_slot(s->name, count);
                if (cached >= 0) {
                    const aip_member_snap_t *cs = &g_aip_cached_snap[cached];
                    s->actor_id = cs->actor_id;
                    s->grow_type = cs->grow_type;
                    s->second_grow_type = cs->second_grow_type;
                    memcpy(s->items, cs->items, sizeof(s->items));
                    if (s->name[0] == L'\0' && cs->name[0] != L'\0') {
                        wcsncpy(s->name, cs->name, 63);
                        s->name[63] = L'\0';
                    }
                    out_pms[count] = g_aip_cached_pm[cached];
                    if (out_pms[count] != NULL && s->level > 0) {
                        aip_encrypt_write((BYTE *)out_pms[count] + 0xD8 + 0x18, s->level);
                    }
                }
            }
            count++;
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        aip_log("ai_party: snapshot SEH exception count=%d\n", count);
    }
    return count;
}

static __int64 __fastcall hook_aip_noti9(__int64 a1, __int64 a2, __int64 a3, __int64 a4)
{
    aip_member_snap_t snaps[AIP_MAX_SLOTS];
    void *pms[AIP_MAX_SLOTS];
    int before = aip_snapshot_party_members(snaps, pms);
    __int64 ret = g_aip_orig_noti9(a1, a2, a3, a4);
    int after = aip_count_ai_members();
    void *local_pm = NULL;
    __try {
        local_pm = aip_get_local_pm();
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        local_pm = NULL;
    }

    if (before > 0 && after == 0 && local_pm != NULL) {
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_live_ai[i] != NULL) {
                void *live = g_aip_live_ai[i];
                g_aip_live_ai[i] = NULL;
                g_aip_live_dungeon[i] = NULL;
                memset(&g_aip_tactic[i], 0, sizeof(g_aip_tactic[i]));
                aip_detach_ai(live);
            }
            g_aip_live_dungeon[i] = NULL;
            g_aip_snap[i] = snaps[i];
            g_aip_loading_pm[i] = pms[i];
            *(void **)(g_aip_loading_aiscript[i] + 0x1510) = pms[i];
            InterlockedExchange(&g_aip_room_woken[i], 0);
        }
        InterlockedExchange(&g_aip_snap_count, before);
        InterlockedExchange(&g_aip_ui_active, 1);
        aip_log("ai_party: activated snapshot count=%d s0=(%d,%d) s1=(%d,%d) s2=(%d,%d) pm0=%p\n",
                before,
                snaps[0].level, snaps[0].actor_id,
                snaps[1].level, snaps[1].actor_id,
                snaps[2].level, snaps[2].actor_id,
                pms[0]);
    } else if (before == 0 && after == 0 && local_pm != NULL && g_aip_ui_active) {
        // Direct dungeon-to-dungeon retry (CMD 72 Option 0): keep snapshot active
        // and clear previous dungeon live pointers so the next dungeon respawns cleanly.
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_live_ai[i] != NULL) {
                void *live = g_aip_live_ai[i];
                g_aip_live_ai[i] = NULL;
                g_aip_live_dungeon[i] = NULL;
                memset(&g_aip_tactic[i], 0, sizeof(g_aip_tactic[i]));
                aip_detach_ai(live);
            }
            g_aip_live_dungeon[i] = NULL;
            InterlockedExchange(&g_aip_room_woken[i], 0);
        }
        aip_log("ai_party: preserved snapshot across retry (count=%ld)\n", g_aip_snap_count);
    } else if (after > 0 || local_pm == NULL) {
        if (g_aip_ui_active) {
            aip_log("ai_party: deactivated (before=%d after=%d local_pm=%p)\n", before, after, local_pm);
        }
        InterlockedExchange(&g_aip_ui_active, 0);
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_live_ai[i] != NULL) {
                void *live = g_aip_live_ai[i];
                g_aip_live_ai[i] = NULL;
                g_aip_live_dungeon[i] = NULL;
                memset(&g_aip_tactic[i], 0, sizeof(g_aip_tactic[i]));
                aip_detach_ai(live);
            }
            g_aip_live_dungeon[i] = NULL;
            InterlockedExchange(&g_aip_room_woken[i], 0);
        }
        if (after > 0 && local_pm != NULL) {
            // Eagerly refresh cached snapshots & loading PMs for all party members in Town
            // so Select Another Dungeon (CMD 72 Option 1) and multi-area warps retain slots 0..2.
            aip_member_snap_t town_snaps[AIP_MAX_SLOTS];
            void *town_pms[AIP_MAX_SLOTS];
            int town_cnt = aip_snapshot_party_members(town_snaps, town_pms);
            for (int i = 0; i < town_cnt && i < AIP_MAX_SLOTS; i++) {
                if (town_snaps[i].valid && town_snaps[i].actor_id != 0) {
                    g_aip_cached_snap[i] = town_snaps[i];
                    if (town_pms[i] != NULL) {
                        g_aip_cached_pm[i] = town_pms[i];
                    }
                }
            }
        }
        if (local_pm == NULL) {
            memset(g_aip_cached_snap, 0, sizeof(g_aip_cached_snap));
            memset(g_aip_cached_pm, 0, sizeof(g_aip_cached_pm));
        }
    }
    return ret;
}

static void aip_ensure_room_ready(void *ai, int call_on_change_room);

static unsigned char __fastcall hook_aip_spawn_ai(void *dungeon, void *desc, int srcIdx, void *r9, void *arg5, void *arg6)
{
    LONG prev_slot = g_aip_spawning_slot;
    int matched = -1;
    if (srcIdx == 0x2710 && desc != NULL) {
        __try {
            if (*(DWORD *)((BYTE *)desc + 0x44) == 0) {
                int ent = aip_decrypt_read((const BYTE *)desc + 4);
                if (ent >= AIP_ENTITY_BASE && ent < AIP_ENTITY_BASE + AIP_MAX_SLOTS) {
                    matched = ent - AIP_ENTITY_BASE;
                }
            }
        } __except (EXCEPTION_EXECUTE_HANDLER) {
            matched = -1;
        }
    }
    if (matched >= 0) {
        if (!g_aip_ui_active) {
            InterlockedExchange(&g_aip_ui_active, 1);
        }
        if (matched >= g_aip_snap_count) {
            InterlockedExchange(&g_aip_snap_count, matched + 1);
        }
        if (!g_aip_snap[matched].valid) {
            if (g_aip_cached_snap[matched].valid) {
                g_aip_snap[matched] = g_aip_cached_snap[matched];
                g_aip_loading_pm[matched] = g_aip_cached_pm[matched];
                *(void **)(g_aip_loading_aiscript[matched] + 0x1510) = g_aip_loading_pm[matched];
            } else {
                memset(&g_aip_snap[matched], 0, sizeof(g_aip_snap[matched]));
                g_aip_snap[matched].valid = 1;
                g_aip_snap[matched].level = 50;
            }
        }
        if (g_aip_live_ai[matched] != NULL) {
            if (g_aip_live_dungeon[matched] == dungeon) {
                void *live = g_aip_live_ai[matched];
                int in_room = 0;
                int is_dead = 1;
                __try {
                    if (r9 != NULL) {
                        in_room = (int)((aip_map_contains_obj_fn)(g_aip_exe + AIP_FN_MAP_CONTAINS_OBJ_RVA))(r9, live);
                    }
                    void **lvt = *(void ***)live;
                    is_dead = (int)((aip_vtbl_is_dead_fn)lvt[0x990 / sizeof(void *)])(live);
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                    in_room = 0;
                    is_dead = 1;
                }
                if (in_room && !is_dead) {
                    aip_ensure_room_ready(live, 1);
                    InterlockedExchange(&g_aip_room_woken[matched], 0);
                    aip_log("ai_party: keep transferred slot=%d live=%p map=%p\n",
                            matched, live, r9);
                    return 1;
                }
                aip_log("ai_party: respawn missing/dead slot=%d old=%p map=%p in_room=%d dead=%d\n",
                        matched, live, r9, in_room, is_dead);
                g_aip_live_ai[matched] = NULL;
                g_aip_live_dungeon[matched] = NULL;
                memset(&g_aip_tactic[matched], 0, sizeof(g_aip_tactic[matched]));
                aip_detach_ai(live);
            } else {
                aip_log("ai_party: new dungeon=%p (prev=%p), replacing slot=%d live=%p\n",
                        dungeon, g_aip_live_dungeon[matched], matched, g_aip_live_ai[matched]);
                void *old_ai = g_aip_live_ai[matched];
                g_aip_live_ai[matched] = NULL;
                g_aip_live_dungeon[matched] = NULL;
                memset(&g_aip_tactic[matched], 0, sizeof(g_aip_tactic[matched]));
                aip_detach_ai(old_ai);
            }
        }
        InterlockedExchange(&g_aip_room_woken[matched], 0);
        InterlockedExchange(&g_aip_spawning_slot, matched);
    }
    unsigned char ok = g_aip_orig_spawn(dungeon, desc, srcIdx, r9, arg5, arg6);
    if (matched >= 0) {
        InterlockedExchange(&g_aip_spawning_slot, prev_slot);
        if (ok && g_aip_live_ai[matched] != NULL) {
            // PickSpawnPos + SetPosition have now completed; wake AI and recompute target from real pos.
            __try {
                void *live = g_aip_live_ai[matched];
                aip_ensure_room_ready(live, 1);
                BYTE *ai_ctrl = *(BYTE **)((BYTE *)live + 0x17660);
                if (ai_ctrl != NULL) {
                    *(void **)(ai_ctrl + 0x6C8) = NULL;
                    *(void **)(ai_ctrl + 0x6F8) = NULL;
                    ((aip_search_target_fn)(g_aip_exe + AIP_FN_AI_SEARCH_TARGET_RVA))(ai_ctrl);
                }
            } __except (EXCEPTION_EXECUTE_HANDLER) {
            }
        }
    }
    return ok;
}

static void aip_normalize_combat_stats(void *ai, BYTE *ai_script)
{
    *(BYTE *)((BYTE *)ai + 0x17300) = 0;
    if (ai_script != NULL) {
        aip_encrypt_write_float(ai_script + 0x1128, 1.0f);
        aip_encrypt_write_float(ai_script + 0xF98, 1.0f);
        // Both [ai_script + 0xE28] ([character status rate] for normal dungeons)
        // and [ai_script + 0xFD8] ([character status rate special]) store 42 encrypted floats.
        for (int i = 0; i < 42; i++) {
            float r = (i == 0) ? 3.0f : (i == 1) ? 5.0f : 1.0f;
            aip_encrypt_write_float(ai_script + 0xE28 + i * 8, r);
            aip_encrypt_write_float(ai_script + 0xFD8 + i * 8, r);
        }
    }
}

static int aip_scale_all_skills(void *ai, BYTE *ai_script, int ai_level, int grow_type, int second_grow_type)
{
    if (ai_script == NULL) {
        return 0;
    }
    void **avt = *(void ***)ai;
    void *info = ((aip_vtbl_get_info_fn)avt[0x1B58 / sizeof(void *)])(ai);
    if (info != NULL) {
        if (grow_type > 0 && *(int *)((BYTE *)info + 0x0C) == 0) {
            *(int *)((BYTE *)info + 0x0C) = grow_type;
        }
        if (second_grow_type > *(int *)((BYTE *)info + 0x10)) {
            *(int *)((BYTE *)info + 0x10) = second_grow_type;
        }
    }
    aip_vtbl_get_skill_fn fn_get_skill = (aip_vtbl_get_skill_fn)avt[0x1DB0 / sizeof(void *)];
    aip_skill_get_max_fn fn_skill_get_max = (aip_skill_get_max_fn)(g_aip_exe + AIP_FN_SKILL_GET_MAX_LEVEL_RVA);
    aip_skill_set_lv_fn fn_skill_set_lv = (aip_skill_set_lv_fn)(g_aip_exe + AIP_FN_SKILL_SET_LEVEL_RVA);
    int leveled = 0;
    for (int vec_idx = 0; vec_idx < 2; vec_idx++) {
        size_t base = (vec_idx == 0) ? 0x5B8 : 0x5D8;
        const int *beg = *(const int **)(ai_script + base);
        const int *end = *(const int **)(ai_script + base + 8);
        if (beg == NULL || end < beg) {
            continue;
        }
        size_t count = (size_t)(end - beg) / 2;
        if (count > 256) {
            count = 256;
        }
        for (size_t k = 0; k < count; k++) {
            int skill_id = beg[k * 2];
            void *sk = fn_get_skill(ai, skill_id, 0);
            if (sk == NULL) {
                continue;
            }
            int max_lv = fn_skill_get_max(sk);
            if (max_lv <= 0) {
                max_lv = 1;
            }
            if (max_lv > 60) {
                max_lv = 60;
            }
            int want_lv = (max_lv <= 1) ? 1 : ((max_lv * ai_level + 99) / 100);
            if (want_lv < 1) {
                want_lv = 1;
            }
            if (want_lv > max_lv) {
                want_lv = max_lv;
            }
            fn_skill_set_lv(sk, 0, want_lv);
            leveled++;
        }
    }
    static const int univ_evade_skills[2] = { AIP_SKILL_QUICK_REBOUND, AIP_SKILL_BACKSTEP };
    for (int u = 0; u < 2; u++) {
        void *sk = fn_get_skill(ai, univ_evade_skills[u], 0);
        if (sk != NULL) {
            fn_skill_set_lv(sk, 0, 1);
            leveled++;
        }
    }
    return leveled;
}

static int aip_is_defensive_skill(int job, int skill_id)
{
    switch (job) {
    case 0:  return (skill_id == 25 || skill_id == 57 || skill_id == 94);
    case 1:  return (skill_id == 43 || skill_id == 6  || skill_id == 37);
    case 2:  return (skill_id == 20 || skill_id == 76);
    case 3:  return (skill_id == 23 || skill_id == 30 || skill_id == 14);
    case 4:  return (skill_id == 29 || skill_id == 34 || skill_id == 64);
    case 5:  return (skill_id == 20 || skill_id == 69);
    case 6:  return (skill_id == 10 || skill_id == 27 || skill_id == 32);
    case 7:  return (skill_id == 43 || skill_id == 6);
    case 8:  return (skill_id == 23 || skill_id == 30);
    case 9:  return (skill_id == 25);
    case 11: return (skill_id == 25 || skill_id == 17);
    case 12: return (skill_id == 15 || skill_id == 25);
    case 13: return (skill_id == 18 || skill_id == 25);
    case 14: return (skill_id == 29 || skill_id == 25);
    case 15: return (skill_id == 16 || skill_id == 25);
    default: return 0;
    }
}

static void aip_tactic_init(int slot, void *ai, BYTE *ai_script)
{
    aip_tactic_state_t *t = &g_aip_tactic[slot];
    memset(t, 0, sizeof(*t));
    t->ai_ptr = ai;
    t->ks_quick_rebound = -1;
    t->ks_backstep = -1;
    t->log_budget = 10;
    if (ai == NULL || ai_script == NULL) {
        return;
    }
    void **avt = *(void ***)ai;
    t->job = ((aip_vtbl_get_int_fn)avt[0x10B8 / sizeof(void *)])(ai);
    void **ks_beg = *(void ***)(ai_script + 0x14D0);
    void **ks_end = *(void ***)(ai_script + 0x14D8);
    if (ks_beg == NULL || ks_end < ks_beg) {
        return;
    }
    ptrdiff_t raw_cnt = ks_end - ks_beg;
    if (raw_cnt > 128) {
        raw_cnt = 128;
    }
    t->ks_count = (int)raw_cnt;
    for (int i = 0; i < t->ks_count; i++) {
        BYTE *ks = (BYTE *)ks_beg[i];
        if (ks == NULL) {
            continue;
        }
        BYTE *step_beg = *(BYTE **)(ks + 0x10);
        BYTE *step_end = *(BYTE **)(ks + 0x18);
        if (step_beg == NULL || step_end <= step_beg) {
            continue;
        }
        size_t nbytes = (size_t)(step_end - step_beg);
        int nsteps = (int)(nbytes / 0xF8);
        if (nsteps > 16) {
            nsteps = 16;
        }
        int skill_id = 0;
        for (int s = 0; s < nsteps; s++) {
            int code = *(int *)(step_beg + (size_t)s * 0xF8);
            if (code > 0x100) {
                skill_id = code - 0x100;
                break;
            }
        }
        if (skill_id == AIP_SKILL_QUICK_REBOUND) {
            t->ks_quick_rebound = i;
        } else if (skill_id == AIP_SKILL_BACKSTEP) {
            t->ks_backstep = i;
        } else if (skill_id > 0 && aip_is_defensive_skill(t->job, skill_id)) {
            if (t->ks_def_count < AIP_MAX_DEF_STREAMS) {
                t->ks_def_idx[t->ks_def_count] = i;
                t->ks_def_skill[t->ks_def_count] = skill_id;
                t->ks_def_count++;
            }
        } else if (skill_id > 0) {
            if (t->ks_off_count < AIP_MAX_OFF_STREAMS) {
                t->ks_off_idx[t->ks_off_count] = i;
                t->ks_off_skill[t->ks_off_count] = skill_id;
                t->ks_off_count++;
            }
        }
    }
}

static void aip_suppress_ks(void *ai, BYTE *ai_script, int ks_idx)
{
    if (ai == NULL || ai_script == NULL || ks_idx < 0) {
        return;
    }
    void **ks_beg = *(void ***)(ai_script + 0x14D0);
    void **ks_end = *(void ***)(ai_script + 0x14D8);
    if (ks_beg == NULL || ks_end <= ks_beg) {
        return;
    }
    int cnt = (int)(ks_end - ks_beg);
    if (ks_idx >= cnt) {
        return;
    }
    BYTE *ks = (BYTE *)ks_beg[ks_idx];
    if (ks == NULL) {
        return;
    }
    DWORD ai_ms = ((aip_timer_elapsed_fn)(g_aip_exe + AIP_FN_TIMER_ELAPSED_RVA))((BYTE *)ai + 0x168);
    *(DWORD *)(ks + 0xA0) = 60000;
    *(DWORD *)(ks + 0xA4) = ai_ms;
    *(BYTE *)(ks + 0xA9) = 0;
}

static int aip_try_cast_skill(void *ai, BYTE *ai_script, int ks_idx, int skill_id, int allow_down_cast)
{
    if (ai == NULL || ai_script == NULL || skill_id <= 0) {
        return 0;
    }
    void **avt = *(void ***)ai;
    void *skill_mgr = ((aip_vtbl_get_ptr_fn)avt[0x2068 / sizeof(void *)])(ai);
    if (skill_mgr == NULL) {
        return 0;
    }
    aip_sm_get_skill_fn fn_get_skill = (aip_sm_get_skill_fn)(g_aip_exe + AIP_FN_SM_GET_SKILL_RVA);
    aip_sm_get_skill_fn fn_get_eff   = (aip_sm_get_skill_fn)(g_aip_exe + AIP_FN_SM_GET_EFF_SKILL_RVA);
    aip_skill_get_enc_id_fn fn_enc_id = (aip_skill_get_enc_id_fn)(g_aip_exe + AIP_FN_SKILL_GET_ENC_ID_RVA);
    aip_skill_is_usable_fn fn_usable = (aip_skill_is_usable_fn)(g_aip_exe + AIP_FN_SKILL_IS_USABLE_RVA);
    aip_skill_is_on_cd_fn fn_on_cd   = (aip_skill_is_on_cd_fn)(g_aip_exe + AIP_FN_SKILL_IS_ON_CD_RVA);
    aip_ai_try_start_ks_fn fn_start  = (aip_ai_try_start_ks_fn)(g_aip_exe + AIP_FN_AI_TRY_START_KS_RVA);
    aip_sm_queue_skill_fn fn_queue   = (aip_sm_queue_skill_fn)(g_aip_exe + AIP_FN_SM_QUEUE_SKILL_RVA);

    void **ks_beg = *(void ***)(ai_script + 0x14D0);
    void **ks_end = *(void ***)(ai_script + 0x14D8);
    int ks_cnt = (ks_beg != NULL && ks_end > ks_beg) ? (int)(ks_end - ks_beg) : 0;

    // Path A: template provides a CKeyStream for this skill.
    if (ks_idx >= 0 && ks_idx < ks_cnt && ks_beg[ks_idx] != NULL) {
        void *sk = fn_get_skill(skill_mgr, skill_id);
        if (sk != NULL) {
            if (allow_down_cast) {
                if (fn_on_cd(sk) != 0) {
                    return 0;
                }
            } else {
                if (fn_usable(sk, ai, 1) == 0) {
                    return 0;
                }
            }
        }
        BYTE *ks = (BYTE *)ks_beg[ks_idx];
        *(BYTE *)(ks + 0xA9) = 1;
        unsigned char ok = fn_start(ai, ks_idx);
        *(BYTE *)(ks + 0xA9) = 0;
        if (ok != 0) {
            return 1;
        }
    }

    // Path B: direct native skill queue (covers professions lacking 46.key / 169.key).
    void *sk = fn_get_eff(skill_mgr, skill_id);
    if (sk == NULL) {
        sk = fn_get_skill(skill_mgr, skill_id);
    }
    if (sk == NULL) {
        return 0;
    }
    if (allow_down_cast) {
        if (fn_on_cd(sk) != 0) {
            return 0;
        }
    } else {
        if (fn_usable(sk, ai, 1) == 0) {
            return 0;
        }
    }
    const BYTE *enc_id = fn_enc_id(sk);
    int eff_id = (enc_id != NULL) ? aip_decrypt_read(enc_id) : skill_id;
    if (eff_id <= 0 || eff_id >= 10000) {
        eff_id = skill_id;
    }
    *(void **)(ai_script + 0x14F0) = NULL;
    void *inp = ((aip_vtbl_get_ptr_fn)avt[0x2060 / sizeof(void *)])(ai);
    if (inp != NULL) {
        void **ivt = *(void ***)inp;
        ((aip_vtbl_void_fn)ivt[0x30 / sizeof(void *)])(inp);
    }
    fn_queue(skill_mgr, eff_id);
    return 1;
}

typedef struct {
    int x;
    int y;
    int rx;
    int ry;
    int is_passive;
} aip_threat_t;

static void aip_tactic_tick(int slot, void *ai, void *local_player, BYTE *ai_script, BYTE *ai_ctrl)
{
    if (ai == NULL || ai_script == NULL || ai_ctrl == NULL) {
        return;
    }
    aip_tactic_state_t *t = &g_aip_tactic[slot];
    if (t->ai_ptr != ai) {
        aip_tactic_init(slot, ai, ai_script);
    }

    // Suppress random auto_*.ai triggers on Quick Rebound, Backstep, and defensive streams.
    aip_suppress_ks(ai, ai_script, t->ks_quick_rebound);
    aip_suppress_ks(ai, ai_script, t->ks_backstep);
    for (int k = 0; k < t->ks_def_count; k++) {
        aip_suppress_ks(ai, ai_script, t->ks_def_idx[k]);
    }

    void **avt = *(void ***)ai;
    aip_vtbl_get_state_fn fn_get_state = (aip_vtbl_get_state_fn)avt[0x0218 / sizeof(void *)];
    aip_vtbl_get_hp_fn fn_get_hp       = (aip_vtbl_get_hp_fn)avt[0x0AF0 / sizeof(void *)];
    aip_vtbl_get_hp_fn fn_get_max_hp   = (aip_vtbl_get_hp_fn)avt[0x0AF8 / sizeof(void *)];

    aip_get_obj_mgr_root_fn fn_root     = (aip_get_obj_mgr_root_fn)(g_aip_exe + AIP_FN_GET_OBJ_MGR_ROOT_RVA);
    aip_get_room_obj_list_fn fn_list    = (aip_get_room_obj_list_fn)(g_aip_exe + AIP_FN_GET_ROOM_OBJ_LIST_RVA);
    aip_obj_list_count_fn fn_cnt        = (aip_obj_list_count_fn)(g_aip_exe + AIP_FN_OBJ_LIST_COUNT_RVA);
    aip_obj_list_at_fn fn_at            = (aip_obj_list_at_fn)(g_aip_exe + AIP_FN_OBJ_LIST_AT_RVA);
    aip_obj_is_enemy_fn fn_is_enemy     = (aip_obj_is_enemy_fn)(g_aip_exe + AIP_FN_OBJ_IS_ENEMY_RVA);
    aip_obj_is_attacking_fn fn_is_atk   = (aip_obj_is_attacking_fn)(g_aip_exe + AIP_FN_OBJ_IS_ATTACKING_RVA);
    aip_obj_get_pos_fn fn_get_x         = (aip_obj_get_pos_fn)(g_aip_exe + AIP_FN_OBJ_GET_POS_X_RVA);
    aip_obj_get_pos_fn fn_get_y         = (aip_obj_get_pos_fn)(g_aip_exe + AIP_FN_OBJ_GET_POS_Y_RVA);
    aip_obj_get_dir_fn fn_get_dir       = (aip_obj_get_dir_fn)(g_aip_exe + AIP_FN_OBJ_GET_DIR_RVA);

    DWORD now = GetTickCount();
    int state = fn_get_state(ai);
    __int64 hp = fn_get_hp(ai);
    __int64 max_hp = fn_get_max_hp(ai);

    if (state == AIP_STATE_DIE || hp <= 0) {
        if (t->evade_move_active) {
            *(BYTE *)(ai_ctrl + 0x10) = 0;
            t->evade_move_active = 0;
        }
        return;
    }
    if (t->prev_hp > 0 && hp < t->prev_hp) {
        t->hurt_until_tick = now + 1200;
    }
    t->prev_hp = hp;

    int ai_x = fn_get_x(ai);
    int ai_y = fn_get_y(ai);

    aip_threat_t threats[16];
    int threat_count = 0;
    int imminent_count = 0;
    int passive_hazard_count = 0;
    int boss_mechanic_active = 0;
    int boss_x = 0, boss_y = 0;
    int near_dist_sq = 0x7FFFFFFF;
    int near_x = ai_x;
    int near_is_passive = 0;

    void *root = fn_root();
    if (root != NULL) {
        void *obj_list = fn_list(root, ai);
        if (obj_list != NULL) {
            int cnt = fn_cnt(obj_list);
            if (cnt > 256) {
                cnt = 256;
            }
            for (int idx = 0; idx < cnt; idx++) {
                void *obj = fn_at(obj_list, idx);
                if (obj == NULL || obj == ai || obj == local_player) {
                    continue;
                }
                if (fn_is_enemy(obj, ai) == 0) {
                    continue;
                }
                void **ovt = *(void ***)obj;
                if (ovt == NULL) {
                    continue;
                }
                int ox = fn_get_x(obj);
                int oy = fn_get_y(obj);
                int dx = ai_x - ox;
                int dy = ai_y - oy;
                int adx = (dx < 0) ? -dx : dx;
                int ady = (dy < 0) ? -dy : dy;
                unsigned char is_active = ((aip_vtbl_is_type_fn)ovt[0x0080 / sizeof(void *)])(obj, 0x11);
                unsigned char is_atk = fn_is_atk(obj);

                if (!is_active) {
                    unsigned char can_atk = ((aip_vtbl_can_atk_fn)ovt[0x0CF0 / sizeof(void *)])(obj);
                    if (is_atk == 0 && can_atk == 0) {
                        continue;
                    }
                    if (adx <= 260 && ady <= 115) {
                        if (threat_count < 16) {
                            threats[threat_count].x = ox;
                            threats[threat_count].y = oy;
                            threats[threat_count].rx = 220;
                            threats[threat_count].ry = 100;
                            threats[threat_count].is_passive = 1;
                            threat_count++;
                        }
                        passive_hazard_count++;
                        if (adx <= 185 && ady <= 85) {
                            imminent_count++;
                        }
                        int dsq = adx * adx + ady * ady;
                        if (dsq < near_dist_sq) {
                            near_dist_sq = dsq;
                            near_x = ox;
                            near_is_passive = 1;
                        }
                    }
                } else {
                    int ost = ((aip_vtbl_get_state_fn)ovt[0x0218 / sizeof(void *)])(obj);
                    __int64 ohp = ((aip_vtbl_get_hp_fn)ovt[0x0AF0 / sizeof(void *)])(obj);
                    if (ost == AIP_STATE_DIE || ohp <= 0) {
                        continue;
                    }
                    __int64 omax = ((aip_vtbl_get_hp_fn)ovt[0x0AF8 / sizeof(void *)])(obj);
                    int is_boss = (max_hp > 0 && omax >= max_hp * 2);
                    if (is_boss && adx <= 600) {
                        if (((aip_vtbl_is_invinc_fn)ovt[0x0418 / sizeof(void *)])(obj) != 0) {
                            boss_mechanic_active = 1;
                            boss_x = ox;
                            boss_y = oy;
                        }
                    }
                    if (is_atk != 0) {
                        unsigned char odir = fn_get_dir(obj);
                        int facing_threat = (odir == 0) ? (dx <= 60) : (dx >= -60);
                        if (!facing_threat && adx > 125) {
                            continue;
                        }
                        int env_x = is_boss ? 360 : 260;
                        int env_y = is_boss ? 130 : 95;
                        int imm_x = is_boss ? 250 : 195;
                        int imm_y = is_boss ? 105 : 82;
                        if (adx <= env_x && ady <= env_y) {
                            if (threat_count < 16) {
                                threats[threat_count].x = ox;
                                threats[threat_count].y = oy;
                                threats[threat_count].rx = is_boss ? 280 : 210;
                                threats[threat_count].ry = is_boss ? 115 : 88;
                                threats[threat_count].is_passive = 0;
                                threat_count++;
                            }
                            if (adx <= imm_x && ady <= imm_y) {
                                imminent_count++;
                            }
                            int dsq = adx * adx + ady * ady;
                            if (dsq < near_dist_sq) {
                                near_dist_sq = dsq;
                                near_x = ox;
                                near_is_passive = 0;
                            }
                        }
                    }
                }
            }
        }
    }

    (void)boss_x;
    (void)boss_y;
    (void)near_is_passive;

    // P1: Quick Rebound (skill 46) when knocked down under threat or after damage.
    if (state == AIP_STATE_DOWN &&
        (threat_count > 0 || (int)(t->hurt_until_tick - now) > 0) &&
        (now - t->last_qr_tick >= 1500)) {
        if (aip_try_cast_skill(ai, ai_script, t->ks_quick_rebound, AIP_SKILL_QUICK_REBOUND, 1)) {
            t->last_qr_tick = now;
            if (t->log_budget > 0) {
                t->log_budget--;
                aip_log("ai_party: tact slot=%d P1 QuickRebound st=%d threats=%d\n", slot, state, threat_count);
            }
            return;
        }
    }

    // P2: Instant defensive/evade skill -> Backstep (169).
    if ((imminent_count > 0 || (state == AIP_STATE_DAMAGE && threat_count > 0)) &&
        state != AIP_STATE_DOWN && state != AIP_STATE_DIE &&
        state != AIP_STATE_JUMP && state != AIP_STATE_HOLD &&
        state != AIP_STATE_QUICK_STAND &&
        (now - t->last_evade_skill_tick >= 1400)) {
        for (int k = 0; k < t->ks_def_count; k++) {
            if (aip_try_cast_skill(ai, ai_script, t->ks_def_idx[k], t->ks_def_skill[k], 0)) {
                t->last_evade_skill_tick = now;
                if (t->log_budget > 0) {
                    t->log_budget--;
                    aip_log("ai_party: tact slot=%d P2 DefSkill=%d st=%d imm=%d\n",
                            slot, t->ks_def_skill[k], state, imminent_count);
                }
                return;
            }
        }
        if (state == AIP_STATE_STAND || state == AIP_STATE_MOVE || state == AIP_STATE_ATTACK) {
            if (aip_try_cast_skill(ai, ai_script, t->ks_backstep, AIP_SKILL_BACKSTEP, 0)) {
                t->last_evade_skill_tick = now;
                if (t->log_budget > 0) {
                    t->log_budget--;
                    aip_log("ai_party: tact slot=%d P2 Backstep st=%d imm=%d pas=%d\n",
                            slot, state, imminent_count, passive_hazard_count);
                }
                if (passive_hazard_count == 0) {
                    return;
                }
            }
        }
    }

    // P3: Y-axis sidestep evasion & boss-mechanic safe-zone follow.
    if (t->evade_move_active) {
        if ((int)(now - t->evade_move_until_tick) >= 0 ||
            (threat_count == 0 && !boss_mechanic_active) ||
            *(BYTE *)(ai_ctrl + 0x10) == 0) {
            *(BYTE *)(ai_ctrl + 0x10) = 0;
            t->evade_move_active = 0;
        }
    }
    if (threat_count > 0 || boss_mechanic_active) {
        if (t->evade_move_active) {
            int dest_unsafe = 0;
            for (int i = 0; i < threat_count; i++) {
                int ddx = t->evade_dest_x - threats[i].x;
                int ddy = t->evade_dest_y - threats[i].y;
                if (ddx < 0) ddx = -ddx;
                if (ddy < 0) ddy = -ddy;
                if (ddx < threats[i].rx && ddy < threats[i].ry) {
                    dest_unsafe = 1;
                    break;
                }
            }
            if (!dest_unsafe) {
                return;
            }
        }

        int can_move = (state == AIP_STATE_STAND || state == AIP_STATE_MOVE ||
                        ((passive_hazard_count >= 2 || boss_mechanic_active) && state != AIP_STATE_HOLD));
        if (can_move) {
            int safe_x = ai_x;
            int safe_y = ai_y;
            int chose_player_safe = 0;

            if ((boss_mechanic_active || passive_hazard_count >= 2) && local_player != NULL) {
                int px = fn_get_x(local_player);
                int py = fn_get_y(local_player);
                int pdx = px - ai_x;
                int pdy = py - ai_y;
                int pad = (pdx < 0 ? -pdx : pdx) + (pdy < 0 ? -pdy : pdy);
                if (pad >= 90 && pad <= 750) {
                    int p_unsafe = 0;
                    for (int i = 0; i < threat_count; i++) {
                        int tx = px - threats[i].x;
                        int ty = py - threats[i].y;
                        if (tx < 0) tx = -tx;
                        if (ty < 0) ty = -ty;
                        if (tx <= threats[i].rx && ty <= threats[i].ry) {
                            p_unsafe = 1;
                            break;
                        }
                    }
                    if (!p_unsafe) {
                        safe_x = px + (slot - 1) * 32;
                        safe_y = py + ((slot & 1) ? 24 : -24);
                        chose_player_safe = 1;
                    }
                }
            }

            if (!chose_player_safe) {
                int away_x = (ai_x >= near_x) ? 1 : -1;
                int cands[6][2];
                cands[0][0] = ai_x;                  cands[0][1] = ai_y - 145;
                cands[1][0] = ai_x;                  cands[1][1] = ai_y + 145;
                cands[2][0] = ai_x + away_x * 135;   cands[2][1] = ai_y - 125;
                cands[3][0] = ai_x + away_x * 135;   cands[3][1] = ai_y + 125;
                cands[4][0] = ai_x + away_x * 210;   cands[4][1] = ai_y;
                cands[5][0] = ai_x - away_x * 140;   cands[5][1] = ai_y + ((ai_y > 380) ? -135 : 135);

                float best_score = -1000000.0f;
                for (int c = 0; c < 6; c++) {
                    int cx = cands[c][0];
                    int cy = cands[c][1];
                    float min_norm = 999.0f;
                    int inside_penalty = 0;
                    for (int i = 0; i < threat_count; i++) {
                        float rx = (float)(threats[i].rx > 1 ? threats[i].rx : 1);
                        float ry = (float)(threats[i].ry > 1 ? threats[i].ry : 1);
                        float nx = (float)(cx - threats[i].x) / rx;
                        float ny = (float)(cy - threats[i].y) / ry;
                        if (nx < 0.0f) nx = -nx;
                        if (ny < 0.0f) ny = -ny;
                        float norm = nx * nx + ny * ny;
                        if (norm < min_norm) {
                            min_norm = norm;
                        }
                        if (nx < 1.0f && ny < 1.0f) {
                            inside_penalty += 1;
                        }
                    }
                    float score = (threat_count > 0 ? min_norm : 1.0f) - (float)inside_penalty * 5.0f;
                    if (cy >= 220 && cy <= 560) {
                        score += 0.35f;
                    }
                    if (score > best_score) {
                        best_score = score;
                        safe_x = cx;
                        safe_y = cy;
                    }
                }
            }

            *(void **)(ai_script + 0x14F0) = NULL;
            *(BYTE *)(ai_ctrl + 0x1C) = 0;
            *(BYTE *)(ai_ctrl + 0x1D) = 0;
            *(int *)(ai_ctrl + 0x14) = safe_x;
            *(int *)(ai_ctrl + 0x18) = safe_y;
            *(BYTE *)(ai_ctrl + 0x10) = 1;
            t->evade_dest_x = safe_x;
            t->evade_dest_y = safe_y;
            t->evade_move_active = 1;
            t->evade_move_until_tick = now + (boss_mechanic_active ? 750 : 520);
            if (t->log_budget > 0) {
                t->log_budget--;
                aip_log("ai_party: tact slot=%d P3 EvadeMove(%d,%d) follow=%d mech=%d threats=%d\n",
                        slot, safe_x, safe_y, chose_player_safe, boss_mechanic_active, threat_count);
            }
            return;
        }
    }

    // P4: Smart offensive skill rotation when safe and in range.
    if (threat_count == 0 && !boss_mechanic_active && !t->evade_move_active &&
        *(void **)(ai_script + 0x14F0) == NULL &&
        (state == AIP_STATE_STAND || state == AIP_STATE_MOVE) &&
        (now - t->last_smart_skill_tick >= 400) &&
        t->ks_off_count > 0) {
        void *tgt = ((aip_ai_ctrl_get_target_fn)(g_aip_exe + AIP_FN_AI_CTRL_GET_TARGET_RVA))(ai_ctrl);
        if (tgt != NULL) {
            void **tvt = *(void ***)tgt;
            int tst = ((aip_vtbl_get_state_fn)tvt[0x0218 / sizeof(void *)])(tgt);
            __int64 thp = ((aip_vtbl_get_hp_fn)tvt[0x0AF0 / sizeof(void *)])(tgt);
            if (tst != AIP_STATE_DIE && thp > 0) {
                int tx = fn_get_x(tgt);
                int ty = fn_get_y(tgt);
                int adx = (ai_x >= tx) ? (ai_x - tx) : (tx - ai_x);
                int ady = (ai_y >= ty) ? (ai_y - ty) : (ty - ai_y);
                if (adx <= 340 && ady <= 85) {
                    void *skill_mgr = ((aip_vtbl_get_ptr_fn)avt[0x2068 / sizeof(void *)])(ai);
                    void **ks_beg = *(void ***)(ai_script + 0x14D0);
                    void **ks_end = *(void ***)(ai_script + 0x14D8);
                    int ks_cnt = (ks_beg != NULL && ks_end > ks_beg) ? (int)(ks_end - ks_beg) : 0;
                    if (skill_mgr != NULL && ks_cnt > 0) {
                        aip_ks_is_on_cd_fn fn_ks_cd = (aip_ks_is_on_cd_fn)(g_aip_exe + AIP_FN_KS_IS_ON_COOLDOWN_RVA);
                        aip_sm_get_skill_fn fn_get_sk = (aip_sm_get_skill_fn)(g_aip_exe + AIP_FN_SM_GET_SKILL_RVA);
                        aip_skill_is_usable_fn fn_usable = (aip_skill_is_usable_fn)(g_aip_exe + AIP_FN_SKILL_IS_USABLE_RVA);
                        aip_ai_try_start_ks_fn fn_start = (aip_ai_try_start_ks_fn)(g_aip_exe + AIP_FN_AI_TRY_START_KS_RVA);
                        for (int n = 0; n < t->ks_off_count; n++) {
                            int cur = (t->next_off_cursor + n) % t->ks_off_count;
                            int kidx = t->ks_off_idx[cur];
                            int sid = t->ks_off_skill[cur];
                            if (kidx < 0 || kidx >= ks_cnt || ks_beg[kidx] == NULL) {
                                continue;
                            }
                            if (fn_ks_cd(ks_beg[kidx]) != 0) {
                                continue;
                            }
                            void *sk = fn_get_sk(skill_mgr, sid);
                            if (sk != NULL && fn_usable(sk, ai, 1) == 0) {
                                continue;
                            }
                            if (fn_start(ai, kidx) != 0) {
                                t->next_off_cursor = (cur + 1) % t->ks_off_count;
                                t->last_smart_skill_tick = now;
                                break;
                            }
                        }
                    }
                }
            }
        }
    }
}

static void aip_configure_controller(void *ai, BYTE *ai_ctrl, int reset_timers)
{
    (void)ai;
    *(void **)(ai_ctrl + 0x908) = NULL;
    *(int *)(ai_ctrl + 0x8E0) = 0;
    *(int *)(ai_ctrl + 0x604) = 0;
    *(int *)(ai_ctrl + 0x600) = 100;
    *(BYTE *)(ai_ctrl + 0x8B0) = 1;
    if (*(int *)(ai_ctrl + 0x660) <= 0 || *(int *)(ai_ctrl + 0x660) > 100) {
        *(int *)(ai_ctrl + 0x660) = 50;
    }
    if (*(int *)(ai_ctrl + 0x7C) <= 0 || *(int *)(ai_ctrl + 0x7C) > 250) {
        *(int *)(ai_ctrl + 0x7C) = 200;
    }
    if (reset_timers) {
        ((aip_ai_ctrl_reset_fn)(g_aip_exe + AIP_FN_AI_CTRL_RESET_TIMERS_RVA))(ai_ctrl);
    }
}

static void aip_ensure_room_ready(void *ai, int call_on_change_room)
{
    if (ai == NULL || g_aip_exe == NULL) {
        return;
    }
    __try {
        *(BYTE *)((BYTE *)ai + 0x17300) = 0;
        *(BYTE *)((BYTE *)ai + 0x17B50) = 0;
        *(BYTE *)((BYTE *)ai + 0x47D) = 1;
        if (*(int *)((BYTE *)ai + 0x17668) == -2) {
            *(int *)((BYTE *)ai + 0x17668) = -1;
        }
        if (call_on_change_room) {
            ((aip_ai_on_change_room_fn)(g_aip_exe + AIP_FN_AI_ON_CHANGE_ROOM_RVA))(ai, 1);
            if (*(int *)((BYTE *)ai + 0x17668) == -2) {
                *(int *)((BYTE *)ai + 0x17668) = -1;
            }
        }
        BYTE *t5e0 = (BYTE *)ai + 0x175E0;
        if (!((aip_timer_is_expired_fn)(g_aip_exe + AIP_FN_TIMER_IS_EXPIRED_RVA))(t5e0)) {
            ((aip_timer_reset_fn)(g_aip_exe + AIP_FN_TIMER_RESET_RVA))(t5e0);
            ((aip_timer_set_en_fn)(g_aip_exe + AIP_FN_TIMER_SET_EN_RVA))(t5e0, 1);
            ((aip_timer_start_fn)(g_aip_exe + AIP_FN_TIMER_START_RVA))(t5e0, 0, 0);
        }
        BYTE *ai_ctrl = *(BYTE **)((BYTE *)ai + 0x17660);
        if (ai_ctrl != NULL) {
            DWORD f668 = *(DWORD *)(ai_ctrl + 0x668 + 0x0C);
            DWORD f688 = *(DWORD *)(ai_ctrl + 0x688 + 0x0C);
            int reset_timers = call_on_change_room ||
                               ((f668 & 3u) != 3u || (f668 & 4u) != 0u) ||
                               ((f688 & 3u) != 3u || (f688 & 4u) != 0u);
            aip_configure_controller(ai, ai_ctrl, reset_timers);
        }
    } __except (EXCEPTION_EXECUTE_HANDLER) {
    }
}

static void aip_apply_snapshot_to_ai(void *ai, int slot)
{
    aip_member_snap_t *s = &g_aip_snap[slot];
    if (!s->valid) {
        return;
    }
    g_aip_live_ai[slot] = ai;
    InterlockedExchange(&g_aip_tick_logs[slot], 0);
    InterlockedExchange(&g_aip_room_woken[slot], 0);
    __try {
        aip_create_item_fn fn_create = (aip_create_item_fn)(g_aip_exe + AIP_FN_CREATE_ITEM_RVA);
        aip_set_wstr_fn fn_setw = (aip_set_wstr_fn)(g_aip_exe + AIP_FN_SET_WSTR_RVA);
        aip_ai_set_level_fn fn_setlv = (aip_ai_set_level_fn)(g_aip_exe + AIP_FN_AI_SET_LEVEL_RVA);
        aip_ai_init_pm_fn fn_initpm = (aip_ai_init_pm_fn)(g_aip_exe + AIP_FN_AI_INIT_PM_RVA);
        aip_pm_set_name_fn fn_pm_setname = (aip_pm_set_name_fn)(g_aip_exe + AIP_FN_PM_SET_NAME_RVA);
        aip_pm_set_charac_fn fn_pm_setch = (aip_pm_set_charac_fn)(g_aip_exe + AIP_FN_PM_SET_CHARAC_RVA);
        aip_pm_get_portrait_fn fn_pm_port = (aip_pm_get_portrait_fn)(g_aip_exe + AIP_FN_PM_GET_PORTRAIT_RVA);

        void **avt = *(void ***)ai;
        aip_vtbl_equip_fn fn_equip = (aip_vtbl_equip_fn)avt[0x1338 / sizeof(void *)];
        int equipped = 0;
        for (int eq = 0; eq < AIP_EQUIP_SLOTS; eq++) {
            int iid = s->items[eq].item_id;
            if (iid <= 0) {
                continue;
            }
            void *item = fn_create(iid, NULL, 1, 0);
            if (item == NULL) {
                continue;
            }
            if (s->items[eq].reinforce > 0) {
                void **ivt = *(void ***)item;
                BYTE *enc_reinf = (BYTE *)((aip_vtbl_get_enc_fn)ivt[0x340 / sizeof(void *)])(item);
                if (enc_reinf != NULL) {
                    aip_encrypt_write(enc_reinf, s->items[eq].reinforce);
                }
            }
            void *old = fn_equip(ai, item, s->items[eq].slot_override, 0, eq);
            if (old != NULL) {
                void **ovt = *(void ***)old;
                ((aip_vtbl_del_fn)ovt[0])(old, 1);
            }
            equipped++;
        }

        BYTE *ai_script = *(BYTE **)((BYTE *)ai + 0x17290);
        BYTE *ai_ctrl_chk = *(BYTE **)((BYTE *)ai + 0x17660);
        if (ai_script == NULL || ai_ctrl_chk == NULL) {
            ((aip_load_ai_script_fn)(g_aip_exe + AIP_FN_AI_LOAD_SCRIPT_RVA))(ai, 0, 0, 1);
            ai_script = *(BYTE **)((BYTE *)ai + 0x17290);
        }
        if (ai_script != NULL && s->name[0] != L'\0') {
            fn_setw(ai_script + 8, s->name);
            ((aip_vtbl_set_name_fn)avt[0x1B98 / sizeof(void *)])(ai, ai_script + 8);
        }
        if (s->level > 0) {
            fn_setlv(ai, s->level);
        }
        aip_normalize_combat_stats(ai, ai_script);
        int skills_leveled = aip_scale_all_skills(ai, ai_script, s->level > 0 ? s->level : 50, s->grow_type, s->second_grow_type);
        ((aip_vtbl_rebuild_fn)avt[0x1BB0 / sizeof(void *)])(ai, 1);
        aip_encrypt_write_float((BYTE *)ai + 0xF58, 1.0f);
        __int64 max_hp = ((aip_vtbl_get_hp_fn)avt[0xAF8 / sizeof(void *)])(ai);
        if (max_hp > 0) {
            ((aip_vtbl_set_hp_fn)avt[0xAE8 / sizeof(void *)])(ai, max_hp, 0, 1);
        }
        __int64 cur_hp = max_hp;
        aip_tactic_init(slot, ai, ai_script);
        size_t skill_count = 0;
        size_t ks_src = 0;
        if (ai_script != NULL) {
            BYTE *ks_begin = *(BYTE **)(ai_script + 0xC68);
            BYTE *ks_end   = *(BYTE **)(ai_script + 0xC70);
            if (ks_begin != NULL && ks_end >= ks_begin) {
                ks_src = (size_t)(ks_end - ks_begin) / 40;
            }
            BYTE *sk_begin = *(BYTE **)(ai_script + 0x14D0);
            BYTE *sk_end   = *(BYTE **)(ai_script + 0x14D8);
            if (sk_begin != NULL && sk_end >= sk_begin) {
                skill_count = (size_t)(sk_end - sk_begin) / sizeof(void *);
            }
        }
        if (ai_script != NULL) {
            void *pm = *(void **)(ai_script + 0x1510);
            if (pm == NULL) {
                fn_initpm(ai);
                pm = *(void **)(ai_script + 0x1510);
            } else if (s->name[0] != L'\0') {
                fn_pm_setname(pm, ai_script + 8);
            }
            if (pm != NULL) {
                if (s->level > 0) {
                    aip_encrypt_write((BYTE *)pm + 0xD8 + 0x18, s->level);
                }
                fn_pm_setch(pm, ai);
                fn_pm_port(pm, 0);
                *(float *)((BYTE *)pm + 0x6FC) = 100.0f;
            }
        }
        void *local_player = ((aip_get_local_player_fn)(g_aip_exe + AIP_FN_GET_LOCAL_PLAYER_RVA))();
        if (local_player != NULL) {
            ((aip_vtbl_set_master_fn)avt[0x10D8 / sizeof(void *)])(ai, local_player);
        }

        int ctrl_before = (g_aip_orig_is_my_control != NULL) ? (int)g_aip_orig_is_my_control(ai) : -1;
        int ctrl_after = (int)((aip_is_my_control_fn)avt[0x540 / sizeof(void *)])(ai);

        size_t phases_lp = 0;
        if (local_player != NULL) {
            BYTE *lp_begin = *(BYTE **)((BYTE *)local_player + 0xE20);
            BYTE *lp_end   = *(BYTE **)((BYTE *)local_player + 0xE28);
            if (lp_begin != NULL && lp_end >= lp_begin) {
                phases_lp = (size_t)(lp_end - lp_begin);
            }
        }
        size_t phases_ai = 0;
        {
            BYTE *ai_begin = *(BYTE **)((BYTE *)ai + 0xE20);
            BYTE *ai_end   = *(BYTE **)((BYTE *)ai + 0xE28);
            if (ai_begin != NULL && ai_end >= ai_begin) {
                phases_ai = (size_t)(ai_end - ai_begin);
            }
        }
        if (phases_ai == 0) {
            aip_set_phases_fn fn_set_phases = (aip_set_phases_fn)(g_aip_exe + AIP_FN_OBJ_SET_PHASES_RVA);
            if (local_player != NULL && phases_lp > 0) {
                fn_set_phases(ai, (const BYTE *)local_player + 0xE18);
            } else {
                struct {
                    void *proxy;
                    BYTE *first;
                    BYTE *last;
                    BYTE *end;
                } fallback_vec;
                BYTE phase0 = 0;
                fallback_vec.proxy = NULL;
                fallback_vec.first = &phase0;
                fallback_vec.last = &phase0 + 1;
                fallback_vec.end = &phase0 + 1;
                fn_set_phases(ai, &fallback_vec);
            }
        }
        size_t phases_ai_after = 0;
        {
            BYTE *ai_begin = *(BYTE **)((BYTE *)ai + 0xE20);
            BYTE *ai_end   = *(BYTE **)((BYTE *)ai + 0xE28);
            if (ai_begin != NULL && ai_end >= ai_begin) {
                phases_ai_after = (size_t)(ai_end - ai_begin);
            }
        }

        BYTE *ai_ctrl = *(BYTE **)((BYTE *)ai + 0x17660);
        void *target_after = NULL;
        aip_ensure_room_ready(ai, 1);
        if (ai_ctrl != NULL) {
            // [ai_ctrl+0x908] is m_pForcedTarget (NOT m_pMaster); setting it to
            // local_player locks Room 1 targeting onto the player. Clear it, set
            // unlimited vision / combat mode / warlike=100, and run SearchTarget.
            *(void **)(ai_ctrl + 0x6C8) = NULL;
            *(void **)(ai_ctrl + 0x6F8) = NULL;
            ((aip_search_target_fn)(g_aip_exe + AIP_FN_AI_SEARCH_TARGET_RVA))(ai_ctrl);
            target_after = *(void **)(ai_ctrl + 0x6C8);
        }
        int tpl_id = aip_decrypt_read((const BYTE *)ai + 0x17298);
        unsigned int no_ai = (unsigned int)(*((const BYTE *)ai + 0x17B00));
        aip_log("ai_party: applied slot=%d ai=%p tpl=%d lv=%d eq=%d sklv=%d hp=%lld/%lld ctrl=%d->%d ph=%llu/%llu->%llu noai=%u ks=%llu/%llu tgt=%p tact(qr=%d bs=%d def=%d off=%d)\n",
                slot, ai, tpl_id, s->level, equipped, skills_leveled,
                (long long)cur_hp, (long long)max_hp, ctrl_before, ctrl_after,
                (unsigned long long)phases_lp, (unsigned long long)phases_ai, (unsigned long long)phases_ai_after,
                no_ai, (unsigned long long)ks_src, (unsigned long long)skill_count, target_after,
                g_aip_tactic[slot].ks_quick_rebound, g_aip_tactic[slot].ks_backstep,
                g_aip_tactic[slot].ks_def_count, g_aip_tactic[slot].ks_off_count);
    } __except (EXCEPTION_EXECUTE_HANDLER) {
        aip_log("ai_party: apply slot=%d ai=%p SEH exception\n", slot, ai);
    }
}

static void __fastcall hook_aip_on_spawned(void *ai, void *dungeon)
{
    g_aip_orig_on_spawned(ai, dungeon);
    LONG slot = g_aip_spawning_slot;
    if (slot >= 0 && slot < g_aip_snap_count && ai != NULL) {
        aip_apply_snapshot_to_ai(ai, (int)slot);
        g_aip_live_dungeon[slot] = dungeon;
    }
}

static void *__fastcall hook_aip_ai_dtor(void *ai, unsigned int flags)
{
    for (int i = 0; i < AIP_MAX_SLOTS; i++) {
        if (g_aip_live_ai[i] == ai) {
            g_aip_live_ai[i] = NULL;
            g_aip_live_dungeon[i] = NULL;
            memset(&g_aip_tactic[i], 0, sizeof(g_aip_tactic[i]));
            aip_detach_ai(ai);
        }
    }
    return g_aip_orig_dtor(ai, flags);
}

static unsigned char __fastcall hook_aip_is_squad_active(void *mgr)
{
    if (mgr != NULL && ((BYTE *)mgr)[0x290] != 0) {
        return 1;
    }
    if (g_aip_ui_active && g_aip_snap_count > 0 && g_aip_exe != NULL) {
        uintptr_t rva = (uintptr_t)_ReturnAddress() - (uintptr_t)g_aip_exe;
        if (rva == 0x37359EA || rva == 0x3747396 || rva == 0x374A66B ||
            rva == 0x4E2CCDE || rva == 0x4E2D1DA) {
            return 1;
        }
    }
    return 0;
}

static void *__fastcall hook_aip_get_squad_ai(void *mgr, int slot)
{
    if (g_aip_ui_active && slot >= 0 && slot < g_aip_snap_count && g_aip_exe != NULL &&
        (mgr == NULL || ((BYTE *)mgr)[0x290] == 0)) {
        uintptr_t rva = (uintptr_t)_ReturnAddress() - (uintptr_t)g_aip_exe;
        if (rva == 0x4E2D220) {
            if (g_aip_live_ai[slot] != NULL) {
                return g_aip_live_ai[slot];
            }
            if (g_aip_loading_pm[slot] != NULL) {
                __try {
                    void *local_pm = aip_get_local_pm();
                    if (local_pm != NULL) {
                        *(float *)((BYTE *)g_aip_loading_pm[slot] + 0x6FC) =
                            *(float *)((BYTE *)local_pm + 0x6FC);
                    }
                } __except (EXCEPTION_EXECUTE_HANDLER) {
                }
                *(void **)(g_aip_loading_aiscript[slot] + 0x1510) = g_aip_loading_pm[slot];
                return &g_aip_loading_shim[slot];
            }
            return NULL;
        }
        if (rva == 0x3749862 || rva == 0x3749881 || rva == 0x3749F76 || rva == 0x3749FA4 ||
            rva == 0x374A1B4 || rva == 0x374A709 || rva == 0x374A71F) {
            return g_aip_live_ai[slot];
        }
    }
    if (mgr != NULL && slot >= 0 && slot < AIP_MAX_SLOTS) {
        return *(void **)((BYTE *)mgr + 0x58 + (ptrdiff_t)slot * 8);
    }
    return NULL;
}

static unsigned char __fastcall hook_aip_is_my_control(void *ai)
{
    if (ai != NULL && g_aip_ui_active) {
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_live_ai[i] == ai) {
                return 1;
            }
        }
        if (g_aip_spawning_slot >= 0) {
            return 1;
        }
    }
    return g_aip_orig_is_my_control(ai);
}

static void __fastcall hook_aip_process_ai(void *ai)
{
    if (g_aip_ui_active && ai != NULL) {
        int slot = -1;
        for (int i = 0; i < AIP_MAX_SLOTS; i++) {
            if (g_aip_live_ai[i] == ai) {
                slot = i;
                break;
            }
        }
        if (slot >= 0) {
            __try {
                aip_encrypt_write_float((BYTE *)ai + 0xF58, 1.0f);

                void *local_player = ((aip_get_local_player_fn)(g_aip_exe + AIP_FN_GET_LOCAL_PLAYER_RVA))();
                if (local_player != NULL) {
                    BYTE *lp_begin = *(BYTE **)((BYTE *)local_player + 0xE20);
                    BYTE *lp_end   = *(BYTE **)((BYTE *)local_player + 0xE28);
                    size_t lp_len = (lp_begin != NULL && lp_end >= lp_begin) ? (size_t)(lp_end - lp_begin) : 0;
                    if (lp_len > 0) {
                        BYTE *ai_begin = *(BYTE **)((BYTE *)ai + 0xE20);
                        BYTE *ai_end   = *(BYTE **)((BYTE *)ai + 0xE28);
                        size_t ai_len = (ai_begin != NULL && ai_end >= ai_begin) ? (size_t)(ai_end - ai_begin) : 0;
                        if (ai_len == 0 || ai_begin[0] != lp_begin[0]) {
                            ((aip_set_phases_fn)(g_aip_exe + AIP_FN_OBJ_SET_PHASES_RVA))(ai, (const BYTE *)local_player + 0xE18);
                        }
                    }
                }

                BYTE f5cd = *((const BYTE *)ai + 0x5CD);
                int wake_room = (f5cd != 0 && InterlockedCompareExchange(&g_aip_room_woken[slot], 1, 0) == 0);
                aip_ensure_room_ready(ai, wake_room);

                BYTE *ai_ctrl = *(BYTE **)((BYTE *)ai + 0x17660);
                BYTE *ai_script = *(BYTE **)((BYTE *)ai + 0x17290);
                if (ai_ctrl != NULL) {
                    if (wake_room) {
                        *(void **)(ai_ctrl + 0x6C8) = NULL;
                        *(void **)(ai_ctrl + 0x6F8) = NULL;
                        ((aip_search_target_fn)(g_aip_exe + AIP_FN_AI_SEARCH_TARGET_RVA))(ai_ctrl);
                    }
                    void *tgt = ((aip_ai_ctrl_get_target_fn)(g_aip_exe + AIP_FN_AI_CTRL_GET_TARGET_RVA))(ai_ctrl);
                    int tgt_bad = (tgt == NULL || tgt == local_player);
                    if (!tgt_bad) {
                        void **tvt = *(void ***)tgt;
                        int tgt_dead = (int)((aip_vtbl_is_dead_fn)tvt[0x990 / sizeof(void *)])(tgt);
                        int tgt_team = ((aip_vtbl_get_team_fn)tvt[0x988 / sizeof(void *)])(tgt);
                        if (tgt_dead || tgt_team == 0) {
                            tgt_bad = 1;
                        }
                    }
                    if (tgt_bad) {
                        *(void **)(ai_ctrl + 0x6C8) = NULL;
                        *(void **)(ai_ctrl + 0x6F8) = NULL;
                        ((aip_search_target_fn)(g_aip_exe + AIP_FN_AI_SEARCH_TARGET_RVA))(ai_ctrl);
                        tgt = ((aip_ai_ctrl_get_target_fn)(g_aip_exe + AIP_FN_AI_CTRL_GET_TARGET_RVA))(ai_ctrl);
                    }
                    if (ai_script != NULL) {
                        aip_tactic_tick(slot, ai, local_player, ai_script, ai_ctrl);
                    }
                    if (InterlockedIncrement(&g_aip_tick_logs[slot]) <= 3) {
                        aip_obj_get_pos_fn fn_x = (aip_obj_get_pos_fn)(g_aip_exe + AIP_FN_OBJ_GET_POS_X_RVA);
                        aip_obj_get_pos_fn fn_y = (aip_obj_get_pos_fn)(g_aip_exe + AIP_FN_OBJ_GET_POS_Y_RVA);
                        int ax = fn_x(ai), ay = fn_y(ai);
                        int tx = 0, ty = 0, ttm = -1, td = -1;
                        if (tgt != NULL) {
                            void **tvt = *(void ***)tgt;
                            tx = fn_x(tgt);
                            ty = fn_y(tgt);
                            ttm = ((aip_vtbl_get_team_fn)tvt[0x988 / sizeof(void *)])(tgt);
                            td = (int)((aip_vtbl_is_dead_fn)tvt[0x990 / sizeof(void *)])(tgt);
                        }
                        void **avt = *(void ***)ai;
                        int st = ((aip_vtbl_get_state_fn)avt[0x460 / sizeof(void *)])(ai);
                        void *act = (ai_script != NULL) ? *(void **)(ai_script + 0x14F0) : NULL;
                        unsigned int t5e0_exp = (unsigned int)((aip_timer_is_expired_fn)(g_aip_exe + AIP_FN_TIMER_IS_EXPIRED_RVA))((BYTE *)ai + 0x175E0);
                        DWORD t5e0_f = *(DWORD *)((BYTE *)ai + 0x175E0 + 0x0C);
                        DWORD t668_f = *(DWORD *)(ai_ctrl + 0x668 + 0x0C);
                        int k668 = *(int *)((BYTE *)ai + 0x17668);
                        unsigned int f47d = (unsigned int)(*((const BYTE *)ai + 0x47D));
                        unsigned int f17b50 = (unsigned int)(*((const BYTE *)ai + 0x17B50));
                        int f1fc = *(int *)((BYTE *)ai + 0x1FC);
                        aip_log("ai_party: tick slot=%d ai=%p pos=(%d,%d) tgt=%p(tm=%d,d=%d,p=%d,%d) st=%d act=%p t5e0=%u/%x t668=%x k668=%d f47d=%u f5cd=%u f17b50=%u f1fc=%d\n",
                                slot, ai, ax, ay, tgt, ttm, td, tx, ty, st, act, t5e0_exp, (unsigned int)t5e0_f, (unsigned int)t668_f, k668, f47d, (unsigned int)f5cd, f17b50, f1fc);
                    }
                }
            } __except (EXCEPTION_EXECUTE_HANDLER) {
            }
        }
    }
    g_aip_orig_process_ai(ai);
}

static void install_ai_party_hooks(void)
{
    if (InterlockedCompareExchange(&g_aip_installed, 1, 0) != 0) {
        return;
    }
    HMODULE exe = GetModuleHandleA(NULL);
    if (exe == NULL) {
        return;
    }
    g_aip_exe = (BYTE *)exe;

    memset(g_aip_loading_vtbl, 0, sizeof(g_aip_loading_vtbl));
    g_aip_loading_vtbl[0x2508 / sizeof(void *)] = (void *)aip_shim_get_aiscript;
    for (int i = 0; i < AIP_MAX_SLOTS; i++) {
        g_aip_loading_shim[i].vtbl = g_aip_loading_vtbl;
        g_aip_loading_shim[i].slot = i;
    }

    static const BYTE exp_is_squad[12] = { 0x0F,0xB6,0x81,0x90,0x02,0x00,0x00,0xC3,0xCC,0xCC,0xCC,0xCC };
    static const BYTE exp_get_ai[12]   = { 0x48,0x63,0xC2,0x48,0x8B,0x44,0xC1,0x58,0xC3,0xCC,0xCC,0xCC };
    static const BYTE exp_noti9[12]    = { 0x48,0x8B,0xC4,0x55,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57 };
    static const BYTE exp_spawn[16]    = { 0x4C,0x89,0x4C,0x24,0x20,0x55,0x56,0x57,0x41,0x54,0x41,0x55,0x41,0x56,0x41,0x57 };
    static const BYTE exp_onsp[16]     = { 0x48,0x89,0x5C,0x24,0x08,0x57,0x48,0x83,0xEC,0x30,0x48,0x8B,0xDA,0x48,0x8B,0xF9 };
    static const BYTE exp_dtor[15]     = { 0x48,0x89,0x5C,0x24,0x08,0x57,0x48,0x83,0xEC,0x20,0x8B,0xFA,0x48,0x8B,0xD9 };
    static const BYTE exp_is_ctrl[16]  = {
        0x40,0x53, 0x48,0x83,0xEC,0x20,
        0x80,0xB9,0x9C,0x49,0x01,0x00,0x00,
        0x48,0x8B,0xD9
    };
    static const BYTE exp_proc_ai[14]  = {
        0x48,0x8B,0xC4, 0x55, 0x57, 0x41,0x56,
        0x48,0x8B,0xEC, 0x48,0x83,0xEC,0x70
    };

    BYTE *p_is_squad = g_aip_exe + AIP_FN_IS_SQUAD_ACTIVE_RVA;
    BYTE *p_get_ai   = g_aip_exe + AIP_FN_GET_SQUAD_AI_RVA;
    BYTE *p_noti9    = g_aip_exe + AIP_FN_NOTI9_HANDLER_RVA;
    BYTE *p_spawn    = g_aip_exe + AIP_FN_SPAWN_AI_RVA;
    BYTE *p_onsp     = g_aip_exe + AIP_FN_AI_ON_SPAWNED_RVA;
    BYTE *p_dtor     = g_aip_exe + AIP_FN_AI_DTOR_RVA;
    BYTE *p_is_ctrl  = g_aip_exe + AIP_FN_AI_IS_MY_CONTROL_RVA;
    BYTE *p_proc_ai  = g_aip_exe + AIP_FN_AI_PROCESS_AI_RVA;

    if (!is_rva_in_exe_image(exe, AIP_FN_IS_SQUAD_ACTIVE_RVA, sizeof(exp_is_squad)) ||
        !is_rva_in_exe_image(exe, AIP_FN_GET_SQUAD_AI_RVA, sizeof(exp_get_ai)) ||
        !is_rva_in_exe_image(exe, AIP_FN_NOTI9_HANDLER_RVA, sizeof(exp_noti9)) ||
        !is_rva_in_exe_image(exe, AIP_FN_SPAWN_AI_RVA, sizeof(exp_spawn)) ||
        !is_rva_in_exe_image(exe, AIP_FN_AI_ON_SPAWNED_RVA, sizeof(exp_onsp)) ||
        !is_rva_in_exe_image(exe, AIP_FN_AI_DTOR_RVA, sizeof(exp_dtor)) ||
        !is_rva_in_exe_image(exe, AIP_FN_AI_IS_MY_CONTROL_RVA, sizeof(exp_is_ctrl)) ||
        !is_rva_in_exe_image(exe, AIP_FN_AI_PROCESS_AI_RVA, sizeof(exp_proc_ai))) {
        aip_log("ai_party: image bounds check failed\n");
        return;
    }
    if (memcmp(p_is_squad, exp_is_squad, sizeof(exp_is_squad)) != 0 ||
        memcmp(p_get_ai,   exp_get_ai,   sizeof(exp_get_ai))   != 0 ||
        memcmp(p_noti9,    exp_noti9,    sizeof(exp_noti9))    != 0 ||
        memcmp(p_spawn,    exp_spawn,    sizeof(exp_spawn))    != 0 ||
        memcmp(p_onsp,     exp_onsp,     sizeof(exp_onsp))     != 0 ||
        memcmp(p_dtor,     exp_dtor,     sizeof(exp_dtor))     != 0 ||
        memcmp(p_is_ctrl,  exp_is_ctrl,  sizeof(exp_is_ctrl))  != 0 ||
        memcmp(p_proc_ai,  exp_proc_ai,  sizeof(exp_proc_ai))  != 0) {
        aip_log("ai_party: prologue mismatch, hooks skipped\n");
        return;
    }

    g_aip_orig_noti9         = (aip_noti9_fn)pf_trampoline(p_noti9, sizeof(exp_noti9));
    g_aip_orig_spawn         = (aip_spawn_ai_fn)pf_trampoline(p_spawn, sizeof(exp_spawn));
    g_aip_orig_on_spawned    = (aip_on_spawned_fn)pf_trampoline(p_onsp, sizeof(exp_onsp));
    g_aip_orig_dtor          = (aip_ai_dtor_fn)pf_trampoline(p_dtor, sizeof(exp_dtor));
    g_aip_orig_is_my_control = (aip_is_my_control_fn)pf_trampoline(p_is_ctrl, sizeof(exp_is_ctrl));
    g_aip_orig_process_ai    = (aip_process_ai_fn)pf_trampoline(p_proc_ai, sizeof(exp_proc_ai));
    if (!g_aip_orig_noti9 || !g_aip_orig_spawn || !g_aip_orig_on_spawned || !g_aip_orig_dtor || !g_aip_orig_is_my_control || !g_aip_orig_process_ai) {
        aip_log("ai_party: trampoline alloc failed\n");
        return;
    }

    int ok = pf_patch_jmp(p_is_squad, (void *)hook_aip_is_squad_active, sizeof(exp_is_squad)) &&
             pf_patch_jmp(p_get_ai,   (void *)hook_aip_get_squad_ai,    sizeof(exp_get_ai))   &&
             pf_patch_jmp(p_noti9,    (void *)hook_aip_noti9,           sizeof(exp_noti9))    &&
             pf_patch_jmp(p_spawn,    (void *)hook_aip_spawn_ai,        sizeof(exp_spawn))    &&
             pf_patch_jmp(p_onsp,     (void *)hook_aip_on_spawned,      sizeof(exp_onsp))     &&
             pf_patch_jmp(p_dtor,     (void *)hook_aip_ai_dtor,         sizeof(exp_dtor))     &&
             pf_patch_jmp(p_is_ctrl,  (void *)hook_aip_is_my_control,   sizeof(exp_is_ctrl))  &&
             pf_patch_jmp(p_proc_ai,  (void *)hook_aip_process_ai,      sizeof(exp_proc_ai));
    aip_log("ai_party: hooks installed ok=%d\n", ok);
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
