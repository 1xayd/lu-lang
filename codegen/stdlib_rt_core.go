package codegen

// stdlibRTCore contains shared helpers for the round-5 standard library
// runtime (value formatting, UTF-8 decoding, Unicode case mapping and a
// documented limited normalization implementation).
const stdlibRTCore = `
/* ================= round-5 standard library helpers ================= */
/* Natural value formatting used by log/errors: integers print without the
 * ".000000" suffix that tostring()/print() use for backward compatibility. */
static Str* rt_val_fmt(Val v) {
    switch (v.tag) {
    case T_NIL: return rt_str_lit("nil", 3);
    case T_BOOL: return v.u.b ? rt_str_lit("true", 4) : rt_str_lit("false", 5);
    case T_STR: return v.u.s ? v.u.s : rt_str_lit("nil", 3);
    case T_INT: {
        char buf[32];
        int n = snprintf(buf, sizeof buf, "%lld", (long long)v.u.i);
        return rt_str_lit(buf, n);
    }
    case T_FLOAT: {
        if (isnan(v.u.f)) return rt_str_lit("nan", 3);
        if (isinf(v.u.f)) return v.u.f < 0 ? rt_str_lit("-inf", 4) : rt_str_lit("inf", 3);
        char buf[64];
        int n = snprintf(buf, sizeof buf, "%.15g", v.u.f);
        return rt_str_lit(buf, n);
    }
    default: return rt_tostr(v);
    }
}

/* ---------------- UTF-8 helpers ---------------- */
/* Decodes one code point from p[0..avail). Invalid sequences consume one byte
 * and report U+FFFD with *bad set to 1. */
static int rt_u8_decode(const unsigned char* p, int64_t avail, int32_t* cp, int* bad) {
    *bad = 0;
    if (avail <= 0) { *cp = 0; *bad = 1; return 0; }
    unsigned char c = p[0];
    if (c < 0x80) { *cp = c; return 1; }
    int need; int32_t v;
    if ((c & 0xE0) == 0xC0) { need = 1; v = c & 0x1F; }
    else if ((c & 0xF0) == 0xE0) { need = 2; v = c & 0x0F; }
    else if ((c & 0xF8) == 0xF0) { need = 3; v = c & 0x07; }
    else { *bad = 1; *cp = 0xFFFD; return 1; }
    if (avail < (int64_t)need + 1) { *bad = 1; *cp = 0xFFFD; return 1; }
    for (int i = 1; i <= need; i++) {
        if ((p[i] & 0xC0) != 0x80) { *bad = 1; *cp = 0xFFFD; return 1; }
        v = (int32_t)(((uint32_t)v << 6) | (uint32_t)(p[i] & 0x3F));
    }
    if ((need == 1 && v < 0x80) || (need == 2 && v < 0x800) || (need == 3 && v < 0x10000) ||
        v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF)) {
        *bad = 1; *cp = 0xFFFD; return 1;
    }
    *cp = v;
    return need + 1;
}

static int rt_u8_encode(int32_t cp, unsigned char* out) {
    if (cp < 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) return 0;
    if (cp < 0x80) { out[0] = (unsigned char)cp; return 1; }
    if (cp < 0x800) {
        out[0] = (unsigned char)(0xC0 | (cp >> 6));
        out[1] = (unsigned char)(0x80 | (cp & 0x3F));
        return 2;
    }
    if (cp < 0x10000) {
        out[0] = (unsigned char)(0xE0 | (cp >> 12));
        out[1] = (unsigned char)(0x80 | ((cp >> 6) & 0x3F));
        out[2] = (unsigned char)(0x80 | (cp & 0x3F));
        return 3;
    }
    out[0] = (unsigned char)(0xF0 | (cp >> 18));
    out[1] = (unsigned char)(0x80 | ((cp >> 12) & 0x3F));
    out[2] = (unsigned char)(0x80 | ((cp >> 6) & 0x3F));
    out[3] = (unsigned char)(0x80 | (cp & 0x3F));
    return 4;
}

static void rt_u8_append_cp(char** out, size_t* len, size_t* cap, int32_t cp) {
    unsigned char b[4];
    int n = rt_u8_encode(cp, b);
    if (n <= 0) rt_die_msg("utf8: invalid code point");
    rt_sb_append(out, len, cap, (const char*)b, (size_t)n);
}

static int64_t rt_u8_len(Str* s) {
    int64_t i = 0, count = 0;
    while (i < s->len) {
        int32_t cp; int bad;
        int n = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (n <= 0) break;
        i += n; count++;
    }
    return count;
}

static Val rt_u8_valid(Str* s) {
    int64_t i = 0;
    while (i < s->len) {
        int32_t cp; int bad;
        int n = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (bad) return rt_box_bool(false);
        if (n <= 0) break;
        i += n;
    }
    return rt_box_bool(true);
}

/* Returns the byte index (0-based) of the nth code point (1-based, negative
 * counts from the end), or -1 when out of range. */
static int64_t rt_u8_byte_index(Str* s, int64_t n) {
    int64_t count = rt_u8_len(s);
    if (n < 0) n = count + n + 1;
    if (n < 1 || n > count) return -1;
    int64_t i = 0, cur = 1;
    while (i < s->len) {
        if (cur == n) return i;
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (step <= 0) break;
        i += step; cur++;
    }
    return -1;
}

static Val rt_u8_sub(Str* s, int64_t i, int64_t j, int hasJ) {
    int64_t count = rt_u8_len(s);
    if (!hasJ) j = count;
    if (i < 0) i = count + i + 1;
    if (j < 0) j = count + j + 1;
    if (i < 1) i = 1;
    if (j > count) j = count;
    if (i > j) return rt_box_str(rt_str_lit("", 0));
    int64_t bi = rt_u8_byte_index(s, i);
    int64_t bj = rt_u8_byte_index(s, j);
    int64_t end = bj;
    int32_t cp; int bad;
    int step = rt_u8_decode(s->data + bj, s->len - bj, &cp, &bad);
    if (step <= 0) step = 1;
    end = bj + step;
    if (bi < 0 || end > s->len) return rt_box_str(rt_str_lit("", 0));
    Str* r = rt_str_new(end - bi);
    memcpy(r->data, s->data + bi, (size_t)(end - bi));
    return rt_box_str(r);
}

static Val rt_u8_codepoint(Str* s, int64_t idx) {
    int64_t bi = rt_u8_byte_index(s, idx);
    if (bi < 0) rt_die_msg("utf8.codepoint: index out of range");
    int32_t cp; int bad;
    rt_u8_decode(s->data + bi, s->len - bi, &cp, &bad);
    if (bad) rt_die_msg("utf8.codepoint: invalid UTF-8 at index");
    return rt_box_int(cp);
}

static Val rt_u8_char(int argc, Val* argv) {
    char* out = NULL; size_t len = 0, cap = 0;
    for (int i = 0; i < argc; i++) {
        if (argv[i].tag != T_INT && argv[i].tag != T_FLOAT) rt_die_msg("utf8.char expects integer code points");
        int64_t raw = (argv[i].tag == T_INT) ? argv[i].u.i : rt_double_to_int_checked(argv[i].u.f, "utf8.char expects integer code points");
        if (raw < 0 || raw > 0x10FFFF || (raw >= 0xD800 && raw <= 0xDFFF)) {
            rt_die_msg("utf8.char: invalid code point");
        }
        unsigned char b[4];
        int n = rt_u8_encode((int32_t)raw, b);
        rt_sb_append(&out, &len, &cap, (const char*)b, (size_t)n);
    }
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return rt_box_str(r);
}

static Str* rt_u8_reverse(Str* s) {
    char* out = NULL; size_t len = 0, cap = 0;
    int64_t i = 0;
    int64_t* offs = NULL; int64_t cnt = 0, capc = 0;
    while (i < s->len) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (step <= 0) break;
        if (cnt == capc) { capc = capc ? capc * 2 : 16; offs = (int64_t*)realloc(offs, (size_t)capc * sizeof(int64_t)); if (!offs) rt_die_msg("out of memory"); }
        offs[cnt++] = i;
        i += step;
    }
    for (int64_t k = cnt - 1; k >= 0; k--) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + offs[k], s->len - offs[k], &cp, &bad);
        rt_sb_append(&out, &len, &cap, (const char*)(s->data + offs[k]), (size_t)step);
    }
    free(offs);
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return r;
}

static Val rt_u8_chars(Str* s) {
    Tbl* t = rt_tbl_new();
    int64_t i = 0, idx = 1;
    while (i < s->len) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (step <= 0) break;
        Str* piece = rt_str_new(step);
        memcpy(piece->data, s->data + i, (size_t)step);
        rt_tbl_set_i(t, idx++, rt_box_str(piece));
        i += step;
    }
    return rt_box_table(t);
}

static Val rt_u8_codepoints(Str* s) {
    Tbl* t = rt_tbl_new();
    int64_t i = 0, idx = 1;
    while (i < s->len) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (step <= 0) break;
        rt_tbl_set_i(t, idx++, rt_box_int(cp));
        i += step;
    }
    return rt_box_table(t);
}

static Val rt_u8_offset(Str* s, int64_t n) {
    int64_t bi = rt_u8_byte_index(s, n);
    return rt_box_int(bi < 0 ? 0 : bi + 1);
}

/* Case mapping for ASCII, Latin-1, Latin Extended-A, Greek and Cyrillic.
 * Characters outside this table are left unchanged (documented subset). */
static int32_t rt_u8_case_cp(int32_t cp, int upper) {
    if (upper) {
        if (cp >= 'a' && cp <= 'z') return cp - 32;
        if (cp == 0xB5) return 0x39C;
        if (cp >= 0xE0 && cp <= 0xFE && cp != 0xF7) return cp - 32;
        if (cp == 0xFF) return 0x178;
        if (cp == 0x131) return 'I';
        if (cp == 0x17F) return 'S';
        if (cp >= 0x100 && cp <= 0x137) return (cp & 1) ? cp - 1 : cp;
        if (cp >= 0x139 && cp <= 0x148) return (cp & 1) ? cp : cp - 1;
        if (cp >= 0x14A && cp <= 0x177) return (cp & 1) ? cp - 1 : cp;
        if (cp >= 0x179 && cp <= 0x17E) return (cp & 1) ? cp : cp - 1;
        if (cp == 0x3C2) return 0x3A3;
        if (cp >= 0x3B1 && cp <= 0x3C1) return cp - 32;
        if (cp >= 0x3C3 && cp <= 0x3CB) return cp - 32;
        if (cp == 0x3AC) return 0x386; if (cp == 0x3AD) return 0x388; if (cp == 0x3AE) return 0x389;
        if (cp == 0x3AF) return 0x38A; if (cp == 0x3CC) return 0x38C; if (cp == 0x3CD) return 0x38E;
        if (cp == 0x3CE) return 0x38F;
        if (cp >= 0x3D8 && cp <= 0x3EF) return (cp & 1) ? cp - 1 : cp;
        if (cp == 0x3F8) return 0x3F7; if (cp == 0x3FB) return 0x3FA;
        if (cp >= 0x430 && cp <= 0x44F) return cp - 32;
        if (cp >= 0x450 && cp <= 0x45F) return cp - 80;
        if (cp >= 0x460 && cp <= 0x481) return (cp & 1) ? cp - 1 : cp;
        if (cp >= 0x48A && cp <= 0x4BF) return (cp & 1) ? cp - 1 : cp;
        if (cp == 0x4CF) return 0x4C0;
        if (cp >= 0x4C1 && cp <= 0x4CE) return (cp & 1) ? cp : cp - 1;
        if (cp >= 0x4D0 && cp <= 0x52F) return (cp & 1) ? cp - 1 : cp;
        if (cp >= 0xFF41 && cp <= 0xFF5A) return cp - 32;
        return cp;
    }
    if (cp >= 'A' && cp <= 'Z') return cp + 32;
    if (cp == 0x130) return 'i'; /* + U+0307 appended by rt_u8_case */
    if (cp >= 0xC0 && cp <= 0xDE && cp != 0xD7) return cp + 32;
    if (cp == 0x178) return 0xFF;
    if (cp >= 0x100 && cp <= 0x137) return (cp & 1) ? cp : cp + 1;
    if (cp >= 0x139 && cp <= 0x148) return (cp & 1) ? cp + 1 : cp;
    if (cp >= 0x14A && cp <= 0x177) return (cp & 1) ? cp : cp + 1;
    if (cp >= 0x179 && cp <= 0x17E) return (cp & 1) ? cp + 1 : cp;
    if (cp >= 0x391 && cp <= 0x3A1) return cp + 32;
    if (cp >= 0x3A3 && cp <= 0x3AB) return cp + 32;
    if (cp == 0x386) return 0x3AC; if (cp == 0x388) return 0x3AD; if (cp == 0x389) return 0x3AE;
    if (cp == 0x38A) return 0x3AF; if (cp == 0x38C) return 0x3CC; if (cp == 0x38E) return 0x3CD;
    if (cp == 0x38F) return 0x3CE;
    if (cp >= 0x3D8 && cp <= 0x3EF) return (cp & 1) ? cp : cp + 1;
    if (cp == 0x3F7) return 0x3F8; if (cp == 0x3FA) return 0x3FB;
    if (cp >= 0x410 && cp <= 0x42F) return cp + 32;
    if (cp >= 0x400 && cp <= 0x40F) return cp + 80;
    if (cp >= 0x460 && cp <= 0x481) return (cp & 1) ? cp : cp + 1;
    if (cp >= 0x48A && cp <= 0x4BF) return (cp & 1) ? cp : cp + 1;
    if (cp == 0x4C0) return 0x4CF;
    if (cp >= 0x4C1 && cp <= 0x4CE) return (cp & 1) ? cp + 1 : cp;
    if (cp >= 0x4D0 && cp <= 0x52F) return (cp & 1) ? cp : cp + 1;
    if (cp >= 0xFF21 && cp <= 0xFF3A) return cp + 32;
    return cp;
}

static Str* rt_u8_case(Str* s, int upper) {
    char* out = NULL; size_t len = 0, cap = 0;
    int64_t i = 0;
    while (i < s->len) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (step <= 0) break;
        if (bad) {
            /* Lu strings are byte strings: preserve invalid bytes verbatim
             * instead of expanding them into U+FFFD. */
            rt_sb_append(&out, &len, &cap, (const char*)s->data + i, 1);
            i += 1;
            continue;
        }
        int32_t m = rt_u8_case_cp(cp, upper);
        rt_u8_append_cp(&out, &len, &cap, m);
        /* U+0130 (Latin capital I with dot above) lowercases to i + U+0307. */
        if (!upper && cp == 0x130) rt_u8_append_cp(&out, &len, &cap, 0x307);
        i += step;
    }
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out);
    return r;
}

/* ---------------- limited Unicode normalization ----------------
 * Canonical decomposition/composition tables cover Latin-1 Supplement,
 * Latin Extended-A, accented Greek and common accented Cyrillic letters.
 * NFKC/NFKD additionally fold fullwidth ASCII, NBSP, common spaces,
 * hyphens and the fi/fl ligatures. Other characters pass through unchanged. */
typedef struct RtNormEnt { int32_t comp, a, b, c; } RtNormEnt;
static const RtNormEnt rt_norm_tab[] = {
    {0xC0,0x41,0x300,0},{0xC1,0x41,0x301,0},{0xC2,0x41,0x302,0},{0xC3,0x41,0x303,0},{0xC4,0x41,0x308,0},{0xC5,0x41,0x30A,0},
    {0xC7,0x43,0x327,0},{0xC8,0x45,0x300,0},{0xC9,0x45,0x301,0},{0xCA,0x45,0x302,0},{0xCB,0x45,0x308,0},
    {0xCC,0x49,0x300,0},{0xCD,0x49,0x301,0},{0xCE,0x49,0x302,0},{0xCF,0x49,0x308,0},
    {0xD1,0x4E,0x303,0},{0xD2,0x4F,0x300,0},{0xD3,0x4F,0x301,0},{0xD4,0x4F,0x302,0},{0xD5,0x4F,0x303,0},{0xD6,0x4F,0x308,0},
    {0xD9,0x55,0x300,0},{0xDA,0x55,0x301,0},{0xDB,0x55,0x302,0},{0xDC,0x55,0x308,0},{0xDD,0x59,0x301,0},
    {0xE0,0x61,0x300,0},{0xE1,0x61,0x301,0},{0xE2,0x61,0x302,0},{0xE3,0x61,0x303,0},{0xE4,0x61,0x308,0},{0xE5,0x61,0x30A,0},
    {0xE7,0x63,0x327,0},{0xE8,0x65,0x300,0},{0xE9,0x65,0x301,0},{0xEA,0x65,0x302,0},{0xEB,0x65,0x308,0},
    {0xEC,0x69,0x300,0},{0xED,0x69,0x301,0},{0xEE,0x69,0x302,0},{0xEF,0x69,0x308,0},
    {0xF1,0x6E,0x303,0},{0xF2,0x6F,0x300,0},{0xF3,0x6F,0x301,0},{0xF4,0x6F,0x302,0},{0xF5,0x6F,0x303,0},{0xF6,0x6F,0x308,0},
    {0xF9,0x75,0x300,0},{0xFA,0x75,0x301,0},{0xFB,0x75,0x302,0},{0xFC,0x75,0x308,0},{0xFD,0x79,0x301,0},{0xFF,0x79,0x308,0},
    {0x100,0x41,0x304,0},{0x101,0x61,0x304,0},{0x102,0x41,0x306,0},{0x103,0x61,0x306,0},{0x104,0x41,0x328,0},{0x105,0x61,0x328,0},
    {0x106,0x43,0x301,0},{0x107,0x63,0x301,0},{0x108,0x43,0x302,0},{0x109,0x63,0x302,0},{0x10A,0x43,0x307,0},{0x10B,0x63,0x307,0},
    {0x10C,0x43,0x30C,0},{0x10D,0x63,0x30C,0},{0x10E,0x44,0x30C,0},{0x10F,0x64,0x30C,0},
    {0x112,0x45,0x304,0},{0x113,0x65,0x304,0},{0x114,0x45,0x306,0},{0x115,0x65,0x306,0},{0x116,0x45,0x307,0},{0x117,0x65,0x307,0},
    {0x118,0x45,0x328,0},{0x119,0x65,0x328,0},{0x11A,0x45,0x30C,0},{0x11B,0x65,0x30C,0},
    {0x11C,0x47,0x302,0},{0x11D,0x67,0x302,0},{0x11E,0x47,0x306,0},{0x11F,0x67,0x306,0},{0x120,0x47,0x307,0},{0x121,0x67,0x307,0},
    {0x122,0x47,0x327,0},{0x123,0x67,0x327,0},{0x124,0x48,0x302,0},{0x125,0x68,0x302,0},
    {0x128,0x49,0x303,0},{0x129,0x69,0x303,0},{0x12A,0x49,0x304,0},{0x12B,0x69,0x304,0},{0x12C,0x49,0x306,0},{0x12D,0x69,0x306,0},
    {0x12E,0x49,0x328,0},{0x12F,0x69,0x328,0},{0x130,0x49,0x307,0},{0x134,0x4A,0x302,0},{0x135,0x6A,0x302,0},
    {0x136,0x4B,0x327,0},{0x137,0x6B,0x327,0},{0x139,0x4C,0x301,0},{0x13A,0x6C,0x301,0},{0x13B,0x4C,0x327,0},{0x13C,0x6C,0x327,0},
    {0x13D,0x4C,0x30C,0},{0x13E,0x6C,0x30C,0},{0x143,0x4E,0x301,0},{0x144,0x6E,0x301,0},{0x145,0x4E,0x327,0},{0x146,0x6E,0x327,0},
    {0x147,0x4E,0x30C,0},{0x148,0x6E,0x30C,0},{0x14C,0x4F,0x304,0},{0x14D,0x6F,0x304,0},{0x14E,0x4F,0x306,0},{0x14F,0x6F,0x306,0},
    {0x150,0x4F,0x30B,0},{0x151,0x6F,0x30B,0},{0x154,0x52,0x301,0},{0x155,0x72,0x301,0},{0x156,0x52,0x327,0},{0x157,0x72,0x327,0},
    {0x158,0x52,0x30C,0},{0x159,0x72,0x30C,0},{0x15A,0x53,0x301,0},{0x15B,0x73,0x301,0},{0x15C,0x53,0x302,0},{0x15D,0x73,0x302,0},
    {0x15E,0x53,0x327,0},{0x15F,0x73,0x327,0},{0x160,0x53,0x30C,0},{0x161,0x73,0x30C,0},{0x162,0x54,0x327,0},{0x163,0x74,0x327,0},
    {0x164,0x54,0x30C,0},{0x165,0x74,0x30C,0},{0x168,0x55,0x303,0},{0x169,0x75,0x303,0},{0x16A,0x55,0x304,0},{0x16B,0x75,0x304,0},
    {0x16C,0x55,0x306,0},{0x16D,0x75,0x306,0},{0x16E,0x55,0x30A,0},{0x16F,0x75,0x30A,0},{0x170,0x55,0x30B,0},{0x171,0x75,0x30B,0},
    {0x172,0x55,0x328,0},{0x173,0x75,0x328,0},{0x174,0x57,0x302,0},{0x175,0x77,0x302,0},{0x176,0x59,0x302,0},{0x177,0x79,0x302,0},
    {0x178,0x59,0x308,0},{0x179,0x5A,0x301,0},{0x17A,0x7A,0x301,0},{0x17B,0x5A,0x307,0},{0x17C,0x7A,0x307,0},{0x17D,0x5A,0x30C,0},{0x17E,0x7A,0x30C,0},
    {0x386,0x391,0x301,0},{0x388,0x395,0x301,0},{0x389,0x397,0x301,0},{0x38A,0x399,0x301,0},{0x38C,0x39F,0x301,0},{0x38E,0x3A5,0x301,0},{0x38F,0x3A9,0x301,0},
    {0x3AA,0x399,0x308,0},{0x3AB,0x3A5,0x308,0},
    {0x3AC,0x3B1,0x301,0},{0x3AD,0x3B5,0x301,0},{0x3AE,0x3B7,0x301,0},{0x3AF,0x3B9,0x301,0},{0x3CA,0x3B9,0x308,0},{0x3CB,0x3C5,0x308,0},
    {0x3CC,0x3BF,0x301,0},{0x3CD,0x3C5,0x301,0},{0x3CE,0x3C9,0x301,0},{0x390,0x3B9,0x308,0x301},{0x3B0,0x3C5,0x308,0x301},
    {0x400,0x415,0x300,0},{0x401,0x415,0x308,0},{0x403,0x413,0x301,0},{0x407,0x406,0x308,0},{0x40C,0x41A,0x301,0},{0x40D,0x418,0x300,0},
    {0x40E,0x423,0x306,0},{0x419,0x418,0x306,0},{0x439,0x438,0x306,0},{0x450,0x435,0x300,0},{0x451,0x435,0x308,0},{0x453,0x433,0x301,0},
    {0x457,0x456,0x308,0},{0x45C,0x43A,0x301,0},{0x45D,0x438,0x300,0},{0x45E,0x443,0x306,0},
};
#define RT_NORM_COUNT ((int)(sizeof(rt_norm_tab)/sizeof(rt_norm_tab[0])))

static int rt_norm_ccc(int32_t cp) {
    if (cp == 0x327 || cp == 0x328) return 202;
    if (cp >= 0x300 && cp <= 0x36F) return 230;
    return 0;
}

static const RtNormEnt* rt_norm_find_comp(int32_t cp) {
    for (int i = 0; i < RT_NORM_COUNT; i++) if (rt_norm_tab[i].comp == cp) return &rt_norm_tab[i];
    return NULL;
}

static int32_t rt_norm_compose(int32_t a, int32_t b) {
    for (int i = 0; i < RT_NORM_COUNT; i++) {
        if (rt_norm_tab[i].a == a && rt_norm_tab[i].b == b && rt_norm_tab[i].c == 0) return rt_norm_tab[i].comp;
    }
    return 0;
}

typedef struct RtCpVec { int32_t* v; int64_t n, cap; } RtCpVec;
static void rt_cp_push(RtCpVec* a, int32_t cp) {
    if (a->n == a->cap) { a->cap = a->cap ? a->cap * 2 : 32; a->v = (int32_t*)realloc(a->v, (size_t)a->cap * sizeof(int32_t)); if (!a->v) rt_die_msg("out of memory"); }
    a->v[a->n++] = cp;
}
/* append with canonical ordering: combining marks are inserted before any
 * trailing marks with a higher combining class */
static void rt_cp_push_ordered(RtCpVec* a, int32_t cp) {
    int ccc = rt_norm_ccc(cp);
    if (ccc != 0 && a->n > 0 && rt_norm_ccc(a->v[a->n - 1]) > ccc) {
        int64_t pos = a->n;
        while (pos > 0 && rt_norm_ccc(a->v[pos - 1]) > ccc) pos--;
        rt_cp_push(a, cp);
        for (int64_t k = a->n - 1; k > pos; k--) a->v[k] = a->v[k - 1];
        a->v[pos] = cp;
    } else {
        rt_cp_push(a, cp);
    }
}

static void rt_norm_decompose_cp(RtCpVec* out, int32_t cp, int compat) {
    if (compat) {
        if (cp == 0xA0 || cp == 0x2000 || cp == 0x2001 || cp == 0x2002 || cp == 0x2003 ||
            cp == 0x2004 || cp == 0x2005 || cp == 0x2006 || cp == 0x2007 || cp == 0x2008 ||
            cp == 0x2009 || cp == 0x200A || cp == 0x202F || cp == 0x205F || cp == 0x3000) {
            rt_cp_push_ordered(out, 0x20); return;
        }
        if (cp >= 0xFF01 && cp <= 0xFF5E) { rt_cp_push_ordered(out, cp - 0xFEE0); return; }
        if (cp >= 0x2010 && cp <= 0x2015) { rt_cp_push_ordered(out, '-'); return; }
        if (cp == 0xFB01) { rt_cp_push_ordered(out, 'f'); rt_cp_push_ordered(out, 'i'); return; }
        if (cp == 0xFB02) { rt_cp_push_ordered(out, 'f'); rt_cp_push_ordered(out, 'l'); return; }
    }
    const RtNormEnt* e = rt_norm_find_comp(cp);
    if (e) {
        rt_cp_push_ordered(out, e->a);
        rt_cp_push_ordered(out, e->b);
        if (e->c) rt_cp_push_ordered(out, e->c);
    } else {
        rt_cp_push_ordered(out, cp);
    }
}

static Str* rt_u8_normalize(Str* s, Str* form) {
    int compat = 0, compose = 1;
    if (form->len == 4 && memcmp(form->data, "NFKC", 4) == 0) { compat = 1; compose = 1; }
    else if (form->len == 4 && memcmp(form->data, "NFKD", 4) == 0) { compat = 1; compose = 0; }
    else if (form->len == 3 && memcmp(form->data, "NFC", 3) == 0) { compat = 0; compose = 1; }
    else if (form->len == 3 && memcmp(form->data, "NFD", 3) == 0) { compat = 0; compose = 0; }
    else rt_die_msg("utf8.normalize: form must be NFC, NFD, NFKC or NFKD");
    RtCpVec dec = {0};
    int64_t i = 0;
    while (i < s->len) {
        int32_t cp; int bad;
        int step = rt_u8_decode(s->data + i, s->len - i, &cp, &bad);
        if (bad) { free(dec.v); rt_die_msg("utf8.normalize: invalid UTF-8 input"); }
        if (step <= 0) break;
        rt_norm_decompose_cp(&dec, cp, compat);
        i += step;
    }
    RtCpVec res = {0};
    if (!compose) {
        for (int64_t k = 0; k < dec.n; k++) rt_cp_push(&res, dec.v[k]);
    } else {
        /* Standard canonical composition with blocking: a mark composes with
         * the last starter only when no intervening mark has an equal or
         * higher combining class. */
        int64_t starter = -1;
        int last_ccc = 0;
        for (int64_t k = 0; k < dec.n; k++) {
            int32_t cp = dec.v[k];
            int ccc = rt_norm_ccc(cp);
            if (starter >= 0 && ccc != 0 && last_ccc < ccc) {
                int32_t comp = rt_norm_compose(res.v[starter], cp);
                if (comp != 0) { res.v[starter] = comp; continue; }
            }
            if (ccc == 0) {
                starter = res.n;
                last_ccc = 0;
            } else {
                last_ccc = ccc;
            }
            rt_cp_push(&res, cp);
        }
    }
    char* out = NULL; size_t len = 0, cap = 0;
    for (int64_t k = 0; k < res.n; k++) rt_u8_append_cp(&out, &len, &cap, res.v[k]);
    Str* r = rt_str_lit(out ? out : "", (int64_t)len);
    free(out); free(dec.v); free(res.v);
    return r;
}
`
