#pragma once
#include <stddef.h>
#include <stdint.h>
#include <windows.h>

#ifdef __cplusplus
extern "C" {
#endif

#define US100_PLUGIN_ABI_VERSION 1u

typedef enum Us100LogLevel {
    US100_LOG_DEBUG = 0,
    US100_LOG_INFO  = 1,
    US100_LOG_WARN  = 2,
    US100_LOG_ERROR = 3,
} Us100LogLevel;

typedef enum Us100Status {
    US100_OK                 =  0,
    US100_ERR_INVALID_ARG    = -1,
    US100_ERR_NOT_FOUND      = -2,
    US100_ERR_NO_MODULE      = -4,
    US100_ERR_MEM_OP_FAILED  = -5,
    US100_ERR_UNSAFE_PROLOG  = -6,
    US100_ERR_TABLE_FULL     = -7,
    US100_ERR_BYTES_MISMATCH = -8,
} Us100Status;

/* 返回非 0 表示拦截消息并直接将 *out_result 返回给 Windows */
typedef int (__fastcall *Us100WndProcHookFn)(
    HWND hwnd, UINT msg, WPARAM wParam, LPARAM lParam,
    LRESULT* out_result, void* userdata);

/* 由 NGClient64.aes ord_6 驱动的周期回调 */
typedef void (__fastcall *Us100TickHookFn)(
    uint64_t tick_ms, uint64_t tick_seq, void* userdata);

/* 对应 DFO.exe+0x3ED8E50 / 0x3EDF9E0 / 0x3EDAFC0 三个 panelfill getter */
typedef int (__fastcall *Us100PanelGetter1Fn)(
    void* obj, uint32_t idx, void* arg3, float* out_val, void* userdata);
typedef int (__fastcall *Us100PanelGetter2Fn)(
    void* obj, uint32_t idx, void* arg3, float* out_val, void* userdata);
typedef int (__fastcall *Us100PanelGetter3Fn)(
    void* obj, uint32_t idx, void* arg3, float* out_val, void* userdata);

typedef struct Us100HostApi {
    uint32_t    struct_size; /* +0x00: 0x90 */
    uint32_t    abi_version; /* +0x04: 1 */
    HMODULE     game_module; /* +0x08: DFO.exe base */
    HMODULE     stub_module; /* +0x10: NGClient64.aes base */
    uint32_t    pid;         /* +0x18 */
    uint32_t    _pad;        /* +0x1C */
    const char* game_dir;    /* +0x20: UTF-8 */
    const char* plugins_dir; /* +0x28: UTF-8 */

    void (__fastcall *log)(int level, const char* tag, const char* msg); /* +0x30 */

    int (__fastcall *patch_rva)(
        uint32_t rva, const void* expected, const void* patch, uint32_t size); /* +0x38 */

    int (__fastcall *read_rva)(
        uint32_t rva, void* out_buf, uint32_t size); /* +0x40 */

    int (__fastcall *install_trampoline)(
        uint32_t rva, const void* expected, uint32_t steal_len,
        void* detour, void** out_trampoline); /* +0x48 */

    int (__fastcall *register_wndproc_hook)(
        Us100WndProcHookFn fn, void* userdata); /* +0x50 */
    int (__fastcall *unregister_wndproc_hook)(int handle); /* +0x58 */

    int (__fastcall *register_tick_hook)(
        Us100TickHookFn fn, void* userdata); /* +0x60 */
    int (__fastcall *unregister_tick_hook)(int handle); /* +0x68 */

    int (__fastcall *register_panelfill_hook)(
        Us100PanelGetter1Fn fn1, Us100PanelGetter2Fn fn2,
        Us100PanelGetter3Fn fn3, void* userdata); /* +0x70 */
    int (__fastcall *unregister_panelfill_hook)(int handle); /* +0x78 */

    int (__fastcall *config_get_int)(
        const char* key, int default_val); /* +0x80 */
    int (__fastcall *config_get_string)(
        const char* key, const char* default_val,
        char* out_buf, uint32_t out_size); /* +0x88 */
} Us100HostApi;

typedef struct Us100PluginInfo {
    uint32_t struct_size;   /* +0x00: 0x1A8 (host pre-fills) */
    uint32_t abi_version;   /* +0x04: 1     (host pre-fills) */
    char     name[64];      /* +0x08 */
    char     version[32];   /* +0x48 */
    char     reserved[320]; /* +0x68 */
} Us100PluginInfo;

#if defined(__cplusplus)
static_assert(sizeof(Us100HostApi) == 0x90, "Us100HostApi size must be 0x90");
static_assert(offsetof(Us100HostApi, config_get_string) == 0x88, "config_get_string offset must be 0x88");
static_assert(sizeof(Us100PluginInfo) == 0x1A8, "Us100PluginInfo size must be 0x1A8");
#elif defined(__STDC_VERSION__) && (__STDC_VERSION__ >= 201112L)
_Static_assert(sizeof(Us100HostApi) == 0x90, "Us100HostApi size must be 0x90");
_Static_assert(offsetof(Us100HostApi, config_get_string) == 0x88, "config_get_string offset must be 0x88");
_Static_assert(sizeof(Us100PluginInfo) == 0x1A8, "Us100PluginInfo size must be 0x1A8");
#endif

/* 插件 DLL 必须导出（返回 0 表示初始化成功） */
__declspec(dllexport) int __fastcall us100_client_plugin_init(
    const Us100HostApi* host, Us100PluginInfo* out_info);

/* 插件 DLL 可选导出（WM_NCDESTROY 时触发） */
__declspec(dllexport) void __fastcall us100_client_plugin_shutdown(void);

#ifdef __cplusplus
}
#endif
