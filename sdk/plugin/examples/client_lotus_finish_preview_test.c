/* Standalone ABI contract test; never loads or runs the game. */
#include "client_lotus_finish_preview.c"
#include <stdio.h>

static uint8_t mapped[6];
static int writes;
static int refuse_after_write;

static int32_t read_stub(uint32_t rva, uint8_t *out, uint32_t size)
{
    if (rva != finish_rva || size != sizeof(mapped) || (refuse_after_write && writes == 1))
        return US100_ERR_FAILED;
    memcpy(out, mapped, sizeof(mapped));
    return US100_OK;
}

static int32_t patch_stub(uint32_t rva, const uint8_t *old, const uint8_t *next, uint32_t size)
{
    if (rva != finish_rva || size != sizeof(mapped) || memcmp(old, mapped, sizeof(mapped)) != 0)
        return US100_ERR_MISMATCH;
    ++writes;
    memcpy(mapped, next, sizeof(mapped));
    return US100_OK;
}

int wmain(int argc, wchar_t **argv)
{
    US100ClientHostAPI host = {0};
    host.read_memory = read_stub;
    host.patch_bytes = patch_stub;
    if (argc != 2 || !matches_stock_file(argv[1]))
        return 1;
    if (apply_finish_branch(&host) != US100_ERR_MISMATCH || writes != 0)
        return 2;
    memcpy(mapped, stock_branch, sizeof(mapped));
    if (apply_finish_branch(&host) != US100_OK || writes != 1 ||
        memcmp(mapped, finish_branch, sizeof(mapped)) != 0)
        return 3;
    if (apply_finish_branch(&host) != US100_ERR_MISMATCH || writes != 1)
        return 4;
    writes = 0;
    refuse_after_write = 1;
    memcpy(mapped, stock_branch, sizeof(mapped));
    if (apply_finish_branch(&host) != US100_ERR_FAILED || writes != 2 ||
        memcmp(mapped, stock_branch, sizeof(mapped)) != 0)
        return 5;
    puts("Pinned stock file; only the exact 6-byte preview branch changes, and failed readback is rolled back.");
    return 0;
}
