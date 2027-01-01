/*
 * rui_helper.c — tiny aarch64 Linux helper that finds and patches the Android Auto
 * stream-resolution switch inside Mercedes NTG6 / HU6 RemoteUI.
 *
 * It is pushed to the head unit over the root channel (a few tens of KB) and runs there.
 * The RemoteUI binary is never uploaded to the phone: the helper reads it locally, locates
 * `CVideoResolution720P::generateStreamConfigurationImpl` by its .rodata log string and
 * ADRP+ADD reference, then rewrites the MOVZ Wd,#imm resolution pairs inside that function:
 *
 *     960x540 -> 1920x720
 *     1280x720 -> 1920x720
 *     1280x704 -> 1920x720
 *
 * The original word is always checked to be a MOVZ with a known resolution immediate before
 * anything is written. Unsupported layouts fail closed.
 *
 * Build (static musl, small enough to push over the shell):
 *   zig cc -target aarch64-linux-musl -Os -static -s -o rui_helper rui_helper.c
 *
 * This file is part of EightThree and is licensed GPL-3.0-or-later.
 */
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#define ANCHOR "VideoResolution720P::generateStreamConfigurationImpl"

typedef struct {
    char name[64];
    uint64_t addr;
    uint64_t off;
    uint64_t size;
} Sec;

typedef struct {
    uint64_t va;
    uint64_t off;
    uint32_t oldw;
    uint32_t neww;
    int rd;
    unsigned oldv;
    unsigned newv;
    char kind; /* 'W' or 'H' */
} Site;

static uint32_t rd32(const unsigned char *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}
static void wr32(unsigned char *p, uint32_t w) {
    p[0] = (unsigned char)(w & 0xff);
    p[1] = (unsigned char)((w >> 8) & 0xff);
    p[2] = (unsigned char)((w >> 16) & 0xff);
    p[3] = (unsigned char)((w >> 24) & 0xff);
}
static uint16_t rd16(const unsigned char *p) { return (uint16_t)(p[0] | (p[1] << 8)); }
static uint64_t rd64(const unsigned char *p) { return (uint64_t)rd32(p) | ((uint64_t)rd32(p + 4) << 32); }

static unsigned char *read_all(const char *path, size_t *out_len) {
    int fd = open(path, O_RDONLY);
    if (fd < 0) return NULL;
    struct stat st;
    if (fstat(fd, &st) != 0 || st.st_size <= 0 || st.st_size > (off_t)256 * 1024 * 1024) {
        close(fd);
        return NULL;
    }
    size_t len = (size_t)st.st_size;
    unsigned char *buf = malloc(len);
    if (!buf) { close(fd); return NULL; }
    size_t got = 0;
    while (got < len) {
        ssize_t n = read(fd, buf + got, len - got);
        if (n <= 0) { free(buf); close(fd); return NULL; }
        got += (size_t)n;
    }
    close(fd);
    *out_len = len;
    return buf;
}

static int parse_sections(const unsigned char *d, size_t len, Sec *secs, int maxsecs, int *nsecs) {
    if (len < 64 || memcmp(d, "\x7f" "ELF", 4) != 0 || d[4] != 2 || d[5] != 1) return -1;
    if (rd16(d + 18) != 183) return -1; /* EM_AARCH64 */
    uint64_t shoff = rd64(d + 40);
    uint16_t shentsize = rd16(d + 58);
    uint16_t shnum = rd16(d + 60);
    uint16_t shstrndx = rd16(d + 62);
    if (shentsize < 64 || shnum == 0 || shstrndx >= shnum) return -1;
    if (shoff > len || (uint64_t)shnum * shentsize > len - shoff) return -1;
    uint64_t str_off = rd64(d + shoff + (uint64_t)shstrndx * shentsize + 24);
    uint64_t str_size = rd64(d + shoff + (uint64_t)shstrndx * shentsize + 32);
    if (str_off > len || str_size > len - str_off) return -1;
    int n = 0;
    for (int i = 0; i < shnum && n < maxsecs; i++) {
        const unsigned char *sh = d + shoff + (uint64_t)i * shentsize;
        uint32_t nameoff = rd32(sh);
        uint32_t type = rd32(sh + 4);
        uint64_t addr = rd64(sh + 16);
        uint64_t off = rd64(sh + 24);
        uint64_t size = rd64(sh + 32);
        if (type == 8 /* SHT_NOBITS */ || nameoff >= str_size) continue;
        if (off > len || size > len - off) continue;
        const char *nm = (const char *)(d + str_off + nameoff);
        size_t nl = strnlen(nm, (size_t)(str_size - nameoff));
        if (nl == 0 || nl >= sizeof(secs[n].name)) continue;
        memcpy(secs[n].name, nm, nl);
        secs[n].name[nl] = 0;
        secs[n].addr = addr;
        secs[n].off = off;
        secs[n].size = size;
        n++;
    }
    *nsecs = n;
    return 0;
}

static const Sec *find_sec(const Sec *secs, int n, const char *name) {
    for (int i = 0; i < n; i++) if (strcmp(secs[i].name, name) == 0) return &secs[i];
    return NULL;
}

static int movz32(uint32_t w, unsigned *imm, int *rd) {
    /* MOVZ Wd, #imm16, LSL #0  (sf=0, opc=10, hw=00) */
    if ((w & 0xFF800000u) != 0x52800000u) return 0;
    if (((w >> 21) & 3u) != 0) return 0;
    *imm = (w >> 5) & 0xffffu;
    *rd = (int)(w & 31u);
    return 1;
}

static int is_width(unsigned v) { return v == 960 || v == 1280 || v == 1920; }
static int is_height(unsigned v) { return v == 540 || v == 704 || v == 720; }

static int find_pairs(const unsigned char *d, const Sec *text, const Sec *rodata,
                      Site *sites, int maxsites, uint64_t *fn_xref, uint64_t *anchor_va) {
    size_t alen = strlen(ANCHOR);
    const unsigned char *hit = NULL;
    uint64_t str_va = 0;
    for (size_t i = 0; i + alen <= rodata->size; i++) {
        if (memcmp(d + rodata->off + i, ANCHOR, alen) == 0) {
            hit = d + rodata->off + i;
            str_va = rodata->addr + i;
            break;
        }
    }
    if (!hit) return 0;

    /* Find ADRP+ADD pairs in .text that materialize str_va. */
    uint64_t xref = 0;
    for (uint64_t i = 0; i + 8 <= text->size; i += 4) {
        uint32_t w1 = rd32(d + text->off + i);
        uint32_t w2 = rd32(d + text->off + i + 4);
        if ((w1 & 0x9F000000u) != 0x90000000u) continue;
        if ((w2 & 0xFF800000u) != 0x91000000u) continue;
        uint32_t rd = w1 & 31u;
        if ((w2 & 31u) != rd || ((w2 >> 5) & 31u) != rd) continue;
        int64_t immlo = (int64_t)((w1 >> 29) & 3u);
        int64_t immhi = (int64_t)((w1 >> 5) & 0x7ffffu);
        int64_t imm = (immhi << 2) | immlo;
        if (imm & (1LL << 20)) imm -= (1LL << 21);
        uint64_t pc = text->addr + i;
        uint64_t page = (pc & ~0xfffULL) + ((uint64_t)imm << 12);
        uint64_t target = page + ((w2 >> 10) & 0xfffu);
        if (target == str_va) { xref = pc + 4; break; }
    }
    if (!xref) return 0;
    *fn_xref = xref;
    if (anchor_va) *anchor_va = str_va;

    /* The resolution switch sits within a few hundred bytes of the log-string reference. */
    uint64_t lo = xref > 0x180 ? (xref - 0x180) & ~3ULL : text->addr;
    uint64_t hi = xref + 0x320;
    if (hi > text->addr + text->size) hi = text->addr + text->size;
    if (lo < text->addr) lo = text->addr;
    uint64_t start = text->off + (lo - text->addr);
    uint64_t end = text->off + (hi - text->addr);
    if (end > text->off + text->size) end = text->off + text->size;

    int n = 0;
    for (uint64_t off = start; off + 4 <= end && n + 2 <= maxsites; off += 4) {
        uint32_t ww = rd32(d + off);
        unsigned wv; int wrd;
        if (!movz32(ww, &wv, &wrd) || !is_width(wv)) continue;
        /* Pair with the nearest following MOVZ height within four instructions. */
        for (uint64_t hoff = off + 4; hoff <= off + 16 && hoff + 4 <= end; hoff += 4) {
            uint32_t hw = rd32(d + hoff);
            unsigned hv; int hrd;
            if (!movz32(hw, &hv, &hrd) || !is_height(hv)) continue;
            uint64_t wva = text->addr + (off - text->off);
            uint64_t hva = text->addr + (hoff - text->off);
            uint32_t nw = 0x52800000u | (1920u << 5) | (uint32_t)(wrd & 31);
            uint32_t nh = 0x52800000u | (720u << 5) | (uint32_t)(hrd & 31);
            sites[n].va = wva; sites[n].off = off; sites[n].oldw = ww; sites[n].neww = (wv == 1920 ? ww : nw);
            sites[n].rd = wrd; sites[n].oldv = wv; sites[n].newv = 1920; sites[n].kind = 'W'; n++;
            sites[n].va = hva; sites[n].off = hoff; sites[n].oldw = hw; sites[n].neww = (hv == 720 ? hw : nh);
            sites[n].rd = hrd; sites[n].oldv = hv; sites[n].newv = 720; sites[n].kind = 'H'; n++;
            off = hoff; /* continue after this height */
            break;
        }
    }
    return n;
}

/* Find the projection window-selector pair used by RemoteUI's compositor: MOVZ Wd,#1280
 * followed 8 bytes later by MOVZ Wd,#708 (stock), or #1920/#720 after patching. This is the
 * field-proven CarPlay window lever; on some builds Android Auto needs it as well, otherwise
 * the 1920-wide stream is still composed into a 1280x708 window and then stretched by the HMI.
 * Returns 1 and fills out[0..1] only when exactly one such pair exists. */
static int find_window_pair(const unsigned char *d, const Sec *text, Site *out) {
    int found = 0;
    Site tmp[2];
    for (uint64_t i = 0; i + 12 <= text->size; i += 4) {
        uint32_t w1 = rd32(d + text->off + i);
        uint32_t w2 = rd32(d + text->off + i + 8);
        unsigned v1, v2; int rd1, rd2;
        if (!movz32(w1, &v1, &rd1) || !movz32(w2, &v2, &rd2)) continue;
        if (rd1 != rd2) continue;
        int is_stock = (v1 == 1280 && v2 == 708);
        int is_patched = (v1 == 1920 && v2 == 720);
        if (!is_stock && !is_patched) continue;
        uint32_t nw = 0x52800000u | (1920u << 5) | (uint32_t)(rd1 & 31);
        uint32_t nh = 0x52800000u | (720u << 5) | (uint32_t)(rd1 & 31);
        tmp[0].va = text->addr + i;
        tmp[0].off = text->off + i;
        tmp[0].oldw = w1; tmp[0].neww = (v1 == 1920 ? w1 : nw);
        tmp[0].rd = rd1; tmp[0].oldv = v1; tmp[0].newv = 1920; tmp[0].kind = 'w';
        tmp[1].va = text->addr + i + 8;
        tmp[1].off = text->off + i + 8;
        tmp[1].oldw = w2; tmp[1].neww = (v2 == 720 ? w2 : nh);
        tmp[1].rd = rd2; tmp[1].oldv = v2; tmp[1].newv = 720; tmp[1].kind = 'h';
        found++;
        if (found == 1) { out[0] = tmp[0]; out[1] = tmp[1]; }
    }
    return found == 1 ? 1 : 0;
}

static void print_window_sites(const Site *w) {
    printf("WSITE off=%llu va=0x%llx kind=window-W old=0x%08x new=0x%08x from=%u to=%u\n",
           (unsigned long long)w[0].off, (unsigned long long)w[0].va,
           w[0].oldw, w[0].neww, w[0].oldv, w[0].newv);
    printf("WSITE off=%llu va=0x%llx kind=window-H old=0x%08x new=0x%08x from=%u to=%u\n",
           (unsigned long long)w[1].off, (unsigned long long)w[1].va,
           w[1].oldw, w[1].neww, w[1].oldv, w[1].newv);
}

static int pair_count(const Site *s) { return s[0].kind ? 1 : 0; }

static const char *state_of(const Site *sites, int n, int *pairs, int *changed) {
    int p = 0, stock = 0, patched = 0, ch = 0;
    for (int i = 0; i + 1 < n; i += 2) {
        if (sites[i].kind != 'W' || sites[i + 1].kind != 'H') continue;
        p++;
        if (sites[i].oldv == 1920 && sites[i + 1].oldv == 720) patched++;
        else stock++;
        if (sites[i].neww != sites[i].oldw) ch++;
        if (sites[i + 1].neww != sites[i + 1].oldw) ch++;
    }
    *pairs = p; *changed = ch;
    if (p == 0) return "UNSUPPORTED";
    if (stock == 0) return "PATCHED";
    if (patched == 0) return "STOCK";
    return "MIXED";
}

static void print_sites(const Site *sites, int n) {
    for (int i = 0; i + 1 < n; i += 2) {
        if (sites[i].kind != 'W' || sites[i + 1].kind != 'H') continue;
        printf("SITE off=%llu va=0x%llx kind=W old=0x%08x new=0x%08x from=%u to=%u\n",
               (unsigned long long)sites[i].off, (unsigned long long)sites[i].va,
               sites[i].oldw, sites[i].neww, sites[i].oldv, sites[i].newv);
        printf("SITE off=%llu va=0x%llx kind=H old=0x%08x new=0x%08x from=%u to=%u\n",
               (unsigned long long)sites[i + 1].off, (unsigned long long)sites[i + 1].va,
               sites[i + 1].oldw, sites[i + 1].neww, sites[i + 1].oldv, sites[i + 1].newv);
    }
}

int main(int argc, char **argv) {
    if (argc < 3) {
        fprintf(stderr, "usage: %s scan <RemoteUI> | patch <src> <dst>\n", argv[0]);
        return 64;
    }
    int do_patch = strcmp(argv[1], "patch") == 0;
    if (!do_patch && strcmp(argv[1], "scan") != 0) {
        fprintf(stderr, "unknown mode\n");
        return 64;
    }
    if (do_patch && argc < 4) {
        fprintf(stderr, "patch needs <src> <dst>\n");
        return 64;
    }
    const char *src = argv[2];
    const char *dst = do_patch ? argv[3] : NULL;

    size_t len = 0;
    unsigned char *d = read_all(src, &len);
    if (!d) { printf("RESULT=ERR REASON=READ_FAIL path=%s\n", src); return 1; }
    Sec secs[64]; int nsecs = 0;
    if (parse_sections(d, len, secs, 64, &nsecs) != 0) {
        printf("RESULT=ERR REASON=NOT_ELF64_AARCH64\n"); free(d); return 2;
    }
    const Sec *text = find_sec(secs, nsecs, ".text");
    const Sec *rodata = find_sec(secs, nsecs, ".rodata");
    if (!text || !rodata) { printf("RESULT=ERR REASON=NO_TEXT_OR_RODATA\n"); free(d); return 2; }

    Site sites[16]; memset(sites, 0, sizeof(sites));
    uint64_t xref = 0, anchor = 0;
    int n = find_pairs(d, text, rodata, sites, 16, &xref, &anchor);
    int pairs = 0, changed = 0;
    const char *rstate = state_of(sites, n, &pairs, &changed);
    Site ws[2]; memset(ws, 0, sizeof(ws));
    int wfound = find_window_pair(d, text, ws);
    const char *wstate = "ABSENT";
    if (wfound) {
        if (ws[0].oldv == 1280 && ws[1].oldv == 708) wstate = "STOCK";
        else if (ws[0].oldv == 1920 && ws[1].oldv == 720) wstate = "PATCHED";
        else wstate = "MIXED";
        if (ws[0].neww != ws[0].oldw) changed++;
        if (ws[1].neww != ws[1].oldw) changed++;
    }
    const char *state = rstate;
    if (wfound) {
        if (strcmp(rstate, "PATCHED") == 0 && strcmp(wstate, "PATCHED") == 0) state = "PATCHED";
        else if (strcmp(rstate, "STOCK") == 0 && strcmp(wstate, "STOCK") == 0) state = "STOCK";
        else state = "MIXED";
    }
    printf("RESULT=OK\nSTATE=%s\nRSTATE=%s\nWINDOW=%s\nWSTATE=%s\nPAIRS=%d\nXREF=0x%llx\nANCHOR=0x%llx\n",
           state, rstate, wfound ? "YES" : "NO", wstate, pairs,
           (unsigned long long)xref, (unsigned long long)anchor);
    print_sites(sites, n);
    if (wfound) print_window_sites(ws);

    if (pairs < 2) {
        printf("RESULT=ERR REASON=LAYOUT_NOT_RECOGNISED pairs=%d\n", pairs);
        free(d); return 3;
    }
    if (!do_patch) { free(d); return 0; }

    if (strcmp(state, "PATCHED") == 0) {
        printf("RESULT=ALREADY_PATCHED changed=0\n"); free(d); return 0;
    }
    struct stat st;
    if (stat(src, &st) != 0) { printf("RESULT=ERR REASON=STAT_FAIL\n"); free(d); return 1; }
    for (int i = 0; i < n; i++) {
        if (sites[i].neww != sites[i].oldw) wr32(d + sites[i].off, sites[i].neww);
    }
    if (wfound) {
        for (int i = 0; i < 2; i++) {
            if (ws[i].neww != ws[i].oldw) wr32(d + ws[i].off, ws[i].neww);
        }
    }
    int fd = open(dst, O_WRONLY | O_CREAT | O_TRUNC, 0755);
    if (fd < 0) { printf("RESULT=ERR REASON=WRITE_FAIL errno=%d\n", errno); free(d); return 1; }
    size_t put = 0;
    while (put < len) {
        ssize_t w = write(fd, d + put, len - put);
        if (w <= 0) { close(fd); unlink(dst); printf("RESULT=ERR REASON=WRITE_FAIL\n"); free(d); return 1; }
        put += (size_t)w;
    }
    fchmod(fd, st.st_mode & 07777);
    close(fd);
    printf("RESULT=PATCHED changed=%d\n", changed);
    free(d);
    return 0;
}
