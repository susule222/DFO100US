/*
 * US100 local batch preview: let mode 2 reach the existing stage-count
 * comparison. No new UI, packet, assets, credential or security hooks.
 * Build with the documented client ABI; do not copy into the live client.
 */
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <bcrypt.h>
#include <string.h>
#include "../us100_client_plugin.h"

#pragma comment(lib, "bcrypt.lib")

static const uint32_t finish_rva = 0x602859;
static const uint8_t stock_branch[6] = {0x0f, 0x84, 0xa5, 0, 0, 0};
static const uint8_t finish_branch[6] = {0x90, 0x90, 0x90, 0x90, 0x90, 0x90};
static const uint8_t stock_digest[32] = {
    0x5d,0x27,0x6d,0x08,0xfa,0xca,0x85,0xa1,0x98,0x46,0xea,0x7e,0x59,0x5e,0x99,0x93,
    0x16,0x44,0x0b,0xec,0x97,0xe4,0x47,0x62,0x39,0xb1,0x17,0x74,0x0f,0x66,0x29,0x31
};
static const char tag[] = "lotus_finish_preview";

static int matches_stock_file(const wchar_t *path)
{
    HANDLE f = INVALID_HANDLE_VALUE;
    BCRYPT_ALG_HANDLE algorithm = NULL;
    BCRYPT_HASH_HANDLE hash = NULL;
    uint8_t digest[32], *block = NULL, *object = NULL;
    DWORD n = 0, object_len = 0;
    LARGE_INTEGER size;
    int match = 0;
    uint64_t received = 0;
    f = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING,
                    FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    if (f == INVALID_HANDLE_VALUE ||
        !GetFileSizeEx(f, &size) || size.QuadPart != 171276720 ||
        BCryptOpenAlgorithmProvider(&algorithm, BCRYPT_SHA256_ALGORITHM, NULL, 0) != 0 ||
        BCryptGetProperty(algorithm, BCRYPT_OBJECT_LENGTH, (PUCHAR)&object_len,
                          sizeof(object_len), &n, 0) != 0 ||
        n != sizeof(object_len) || object_len == 0 || object_len > 65536)
        goto done;
    object = HeapAlloc(GetProcessHeap(), 0, object_len);
    block = HeapAlloc(GetProcessHeap(), 0, 1u << 17);
    if (!object || !block || BCryptCreateHash(algorithm, &hash, object, object_len, NULL, 0, 0) != 0)
        goto done;
    for (;;) {
        if (!ReadFile(f, block, 1u << 17, &n, NULL))
            goto done;
        if (!n)
            break;
        received += n;
        if (received > (uint64_t)size.QuadPart || BCryptHashData(hash, block, n, 0) != 0)
            goto done;
    }
    match = received == (uint64_t)size.QuadPart &&
        BCryptFinishHash(hash, digest, (ULONG)sizeof(digest), 0) == 0 &&
        memcmp(digest, stock_digest, sizeof(stock_digest)) == 0;
done:
    if (hash) BCryptDestroyHash(hash);
    if (algorithm) BCryptCloseAlgorithmProvider(algorithm, 0);
    if (object) HeapFree(GetProcessHeap(), 0, object);
    if (block) HeapFree(GetProcessHeap(), 0, block);
    if (f != INVALID_HANDLE_VALUE) CloseHandle(f);
    return match;
}

static int32_t apply_finish_branch(const US100ClientHostAPI *host)
{
    uint8_t bytes[sizeof(stock_branch)];
    if (host->read_memory(finish_rva, bytes, sizeof(bytes)) != US100_OK ||
        memcmp(bytes, stock_branch, sizeof(bytes)) != 0)
        return US100_ERR_MISMATCH;
    if (host->patch_bytes(finish_rva, stock_branch, finish_branch, sizeof(bytes)) != US100_OK)
        return US100_ERR_FAILED;
    if (host->read_memory(finish_rva, bytes, sizeof(bytes)) == US100_OK &&
        memcmp(bytes, finish_branch, sizeof(bytes)) == 0)
        return US100_OK;
    /* Restore only if exactly our replacement is there; do not overwrite
       changes made by a different local mod. */
    (void)host->patch_bytes(finish_rva, finish_branch, stock_branch, sizeof(bytes));
    return US100_ERR_FAILED;
}

US100_PLUGIN_EXPORT int32_t us100_client_plugin_init(
    const US100ClientHostAPI *host, US100ClientPluginInfo *out)
{
    wchar_t armed_path[1024], image[1024];
    DWORD armed, n;
    int32_t rc;
    if (!host || !out || host->abi_version != US100_PLUGIN_ABI_VERSION ||
        host->struct_size < sizeof(*host) || out->struct_size < sizeof(*out) ||
        out->abi_version != US100_PLUGIN_ABI_VERSION ||
        host->game_pid != GetCurrentProcessId() || host->game_base != GetModuleHandleW(NULL) ||
        !host->read_memory || !host->patch_bytes || !host->get_ini_int)
        return US100_ERR_UNSUPPORTED;
    /* Require BOTH an explicit per-process image path and a separate
       preview INI. Loading the DLL on its own never changes anything. */
    armed = GetEnvironmentVariableW(L"US100_LOTUS_PREVIEW_IMAGE", armed_path, ARRAYSIZE(armed_path));
    if (armed == 0 || armed >= ARRAYSIZE(armed_path) ||
        host->get_ini_int("lotus_finish_preview:enabled", 0) != 1)
        return US100_ERR_NOT_READY;
    n = GetModuleFileNameW((HMODULE)host->game_base, image, ARRAYSIZE(image));
    if (!n || n >= ARRAYSIZE(image) || _wcsicmp(armed_path, image) != 0 || !matches_stock_file(image))
        return US100_ERR_MISMATCH;
    rc = apply_finish_branch(host);
    if (rc != US100_OK)
        return rc;
    memset(out->name, 0, sizeof(out->name));
    memcpy(out->name, tag, sizeof(tag));
    memset(out->version, 0, sizeof(out->version));
    memcpy(out->version, "0.1.0", sizeof("0.1.0"));
    if (host->log)
        host->log(US100_LOG_INFO, tag, "verified local preview; original Lotus result branch selected");
    return US100_OK;
}

/* No live unpatch while game code can be executing. Closing the isolated
   client removes the in-memory change; nothing on disk was written. */
