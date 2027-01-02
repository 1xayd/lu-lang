package codegen

// stdlibRTCompress implements RFC 1951 DEFLATE (fixed-Huffman LZ77 encoder with
// a stored-block fallback, full inflater), gzip (RFC 1952) and zlib (RFC 1950)
// in self-contained C. Output is fully standard-compatible (gzip -d, zlib).
const stdlibRTCompress = `
/* ---------------- compression: gzip / zlib / raw deflate ---------------- */
static uint32_t rt_crc32_update(uint32_t crc, const unsigned char* p, size_t n) {
    crc = ~crc;
    for (size_t i = 0; i < n; i++) {
        crc ^= p[i];
        for (int k = 0; k < 8; k++) crc = (crc >> 1) ^ (0xEDB88320u & (uint32_t)(-(int32_t)(crc & 1)));
    }
    return ~crc;
}
static uint32_t rt_adler32_update(uint32_t adler, const unsigned char* p, size_t n) {
    uint32_t a = adler & 0xFFFF, b = (adler >> 16) & 0xFFFF;
    for (size_t i = 0; i < n; i++) {
        a = (a + p[i]) % 65521;
        b = (b + a) % 65521;
    }
    return (b << 16) | a;
}

typedef struct RtBitWriter { unsigned char* buf; size_t len, cap; uint64_t bb; int bc; } RtBitWriter;
static void rt_bw_byte(RtBitWriter* w, unsigned char b) {
    if (w->len == w->cap) {
        w->cap = w->cap ? w->cap * 2 : 256;
        w->buf = (unsigned char*)realloc(w->buf, w->cap);
        if (!w->buf) rt_die_msg("out of memory");
    }
    w->buf[w->len++] = b;
}
static void rt_bw_put(RtBitWriter* w, uint32_t bits, int n) {
    w->bb |= ((uint64_t)bits) << w->bc;
    w->bc += n;
    while (w->bc >= 8) {
        rt_bw_byte(w, (unsigned char)(w->bb & 0xFF));
        w->bb >>= 8;
        w->bc -= 8;
    }
}
/* Writes the low n bits of code most-significant-bit first (Huffman order). */
static void rt_bw_put_rev(RtBitWriter* w, uint32_t code, int n) {
    uint32_t r = 0;
    for (int i = 0; i < n; i++) r = (r << 1) | ((code >> i) & 1u);
    rt_bw_put(w, r, n);
}

static const int rt_defl_len_base[29] = {3,4,5,6,7,8,9,10,11,13,15,17,19,23,27,31,35,43,51,59,67,83,99,115,131,163,195,227,258};
static const int rt_defl_len_extra[29] = {0,0,0,0,0,0,0,0,1,1,1,1,2,2,2,2,3,3,3,3,4,4,4,4,5,5,5,5,0};
static const int rt_defl_dist_base[30] = {1,2,3,4,5,7,9,13,17,25,33,49,65,97,129,193,257,385,513,769,1025,1537,2049,3073,4097,6145,8193,12289,16385,24577};
static const int rt_defl_dist_extra[30] = {0,0,0,0,1,1,2,2,3,3,4,4,5,5,6,6,7,7,8,8,9,9,10,10,11,11,12,12,13,13};

static void rt_defl_fixed_lit(RtBitWriter* w, int sym) {
    if (sym <= 143) rt_bw_put_rev(w, (uint32_t)(0x30 + sym), 8);
    else if (sym <= 255) rt_bw_put_rev(w, (uint32_t)(0x190 + (sym - 144)), 9);
    else if (sym <= 279) rt_bw_put_rev(w, (uint32_t)(sym - 256), 7);
    else rt_bw_put_rev(w, (uint32_t)(0xC0 + (sym - 280)), 8);
}
static void rt_defl_put_length(RtBitWriter* w, int len) {
    int idx = 0;
    while (idx < 28 && len >= rt_defl_len_base[idx + 1]) idx++;
    rt_defl_fixed_lit(w, 257 + idx);
    if (rt_defl_len_extra[idx]) rt_bw_put(w, (uint32_t)(len - rt_defl_len_base[idx]), rt_defl_len_extra[idx]);
}
static void rt_defl_put_dist(RtBitWriter* w, int dist) {
    int idx = 0;
    while (idx < 29 && dist >= rt_defl_dist_base[idx + 1]) idx++;
    rt_bw_put_rev(w, (uint32_t)idx, 5);
    if (rt_defl_dist_extra[idx]) rt_bw_put(w, (uint32_t)(dist - rt_defl_dist_base[idx]), rt_defl_dist_extra[idx]);
}

#define RT_LZ_WSIZE 32768
#define RT_LZ_WMASK 32767
#define RT_LZ_HBITS 15
#define RT_LZ_HSIZE (1 << RT_LZ_HBITS)
#define RT_LZ_MAXMATCH 258

static uint32_t rt_lz_hash(const unsigned char* p) {
    uint32_t h = ((uint32_t)p[0] << 10) ^ ((uint32_t)p[1] << 5) ^ (uint32_t)p[2];
    return (h * 2654435761u) >> (32 - RT_LZ_HBITS);
}

static unsigned char* rt_deflate_fixed(const unsigned char* src, size_t n, size_t* outlen) {
    RtBitWriter w; memset(&w, 0, sizeof w);
    rt_bw_put(&w, 1, 1); /* BFINAL */
    rt_bw_put(&w, 1, 2); /* BTYPE = 01 (fixed Huffman) */
    if (n >= 3) {
        int32_t* head = (int32_t*)malloc(RT_LZ_HSIZE * sizeof(int32_t));
        int32_t* prev = (int32_t*)malloc(RT_LZ_WSIZE * sizeof(int32_t));
        if (!head || !prev) { free(head); free(prev); free(w.buf); rt_die_msg("out of memory"); }
        memset(head, 0xFF, RT_LZ_HSIZE * sizeof(int32_t));
        size_t pos = 0;
        while (pos < n) {
            int best_len = 0, best_dist = 0;
            if (pos + 3 <= n) {
                uint32_t h = rt_lz_hash(src + pos);
                int32_t cur = head[h];
                int steps = 0;
                int maxlen = (int)((n - pos) < RT_LZ_MAXMATCH ? (n - pos) : RT_LZ_MAXMATCH);
                while (cur >= 0 && pos - (size_t)cur <= RT_LZ_WSIZE && steps < 128) {
                    size_t c = (size_t)cur;
                    if (best_len < maxlen && src[c + (size_t)best_len] == src[pos + (size_t)best_len]) {
                        int l = 0;
                        while (l < maxlen && src[c + (size_t)l] == src[pos + (size_t)l]) l++;
                        if (l > best_len) {
                            best_len = l; best_dist = (int)(pos - c);
                            if (l >= maxlen) break;
                        }
                    }
                    int32_t nxt = prev[c & RT_LZ_WMASK];
                    if (nxt < 0) break;
                    cur = nxt;
                    steps++;
                }
                prev[pos & RT_LZ_WMASK] = head[h];
                head[h] = (int32_t)pos;
            }
            if (best_len >= 3) {
                rt_defl_put_length(&w, best_len);
                rt_defl_put_dist(&w, best_dist);
                for (int k = 1; k < best_len; k++) {
                    size_t q = pos + (size_t)k;
                    if (q + 3 <= n) {
                        uint32_t h = rt_lz_hash(src + q);
                        prev[q & RT_LZ_WMASK] = head[h];
                        head[h] = (int32_t)q;
                    }
                }
                pos += (size_t)best_len;
            } else {
                rt_defl_fixed_lit(&w, src[pos]);
                pos++;
            }
        }
        free(head); free(prev);
    } else {
        for (size_t i = 0; i < n; i++) rt_defl_fixed_lit(&w, src[i]);
    }
    rt_defl_fixed_lit(&w, 256); /* end of block */
    if (w.bc > 0) { rt_bw_byte(&w, (unsigned char)(w.bb & 0xFF)); w.bb = 0; w.bc = 0; }
    *outlen = w.len;
    return w.buf;
}

static unsigned char* rt_deflate_stored(const unsigned char* src, size_t n, size_t* outlen) {
    size_t blocks = n == 0 ? 1 : (n + 65534) / 65535;
    size_t total = n + blocks * 5;
    unsigned char* out = (unsigned char*)malloc(total ? total : 1);
    if (!out) rt_die_msg("out of memory");
    size_t o = 0, pos = 0;
    for (size_t b = 0; b < blocks; b++) {
        size_t chunk = n - pos;
        if (chunk > 65535) chunk = 65535;
        int final = (b + 1 == blocks);
        out[o++] = (unsigned char)(final ? 1 : 0);
        out[o++] = (unsigned char)(chunk & 0xFF);
        out[o++] = (unsigned char)((chunk >> 8) & 0xFF);
        out[o++] = (unsigned char)((~chunk) & 0xFF);
        out[o++] = (unsigned char)(((~chunk) >> 8) & 0xFF);
        if (chunk) memcpy(out + o, src + pos, chunk);
        o += chunk; pos += chunk;
    }
    *outlen = o;
    return out;
}

static unsigned char* rt_deflate_raw(const unsigned char* src, size_t n, size_t* outlen) {
    size_t flen = 0;
    unsigned char* f = rt_deflate_fixed(src, n, &flen);
    size_t blocks = n == 0 ? 1 : (n + 65534) / 65535;
    size_t slen = n + blocks * 5;
    if (flen <= slen) { *outlen = flen; return f; }
    free(f);
    return rt_deflate_stored(src, n, outlen);
}

/* ---- inflater (stored + fixed + dynamic Huffman blocks) ---- */
typedef struct RtBitReader { const unsigned char* p; size_t len; size_t bitpos; int err; } RtBitReader;
static int rt_br_get(RtBitReader* r, int n) {
    if (n == 0) return 0;
    if (r->bitpos + (size_t)n > r->len * 8) { r->err = 1; return 0; }
    uint32_t v = 0;
    for (int i = 0; i < n; i++) {
        size_t bp = r->bitpos + (size_t)i;
        if (r->p[bp >> 3] & (1u << (bp & 7))) v |= 1u << i;
    }
    r->bitpos += (size_t)n;
    return (int)v;
}
static void rt_br_align(RtBitReader* r) { r->bitpos = (r->bitpos + 7) & ~(size_t)7; }

typedef struct RtHuff { uint16_t count[16]; uint16_t symbol[288]; } RtHuff;
static int rt_huff_build(RtHuff* h, const uint16_t* lengths, int n) {
    for (int len = 0; len <= 15; len++) h->count[len] = 0;
    for (int sym = 0; sym < n; sym++) {
        if (lengths[sym] > 15) return -1;
        h->count[lengths[sym]]++;
    }
    if (h->count[0] == n) return 0;
    int left = 1;
    for (int len = 1; len <= 15; len++) {
        left <<= 1;
        left -= h->count[len];
        if (left < 0) return -1;
    }
    uint16_t offs[16];
    offs[1] = 0;
    for (int len = 1; len < 15; len++) offs[len + 1] = (uint16_t)(offs[len] + h->count[len]);
    for (int sym = 0; sym < n; sym++) {
        if (lengths[sym] != 0) h->symbol[offs[lengths[sym]]++] = (uint16_t)sym;
    }
    return left;
}
static int rt_huff_decode(RtBitReader* r, const RtHuff* h) {
    int code = 0, first = 0, index = 0;
    for (int len = 1; len <= 15; len++) {
        int bit = rt_br_get(r, 1);
        if (r->err) return -1;
        code |= bit;
        int count = h->count[len];
        if (code - count < first) return h->symbol[index + (code - first)];
        index += count;
        first += count;
        first <<= 1;
        code <<= 1;
    }
    r->err = 1;
    return -1;
}

typedef struct RtOutBuf { unsigned char* p; size_t len, cap; } RtOutBuf;
static void rt_ob_put(RtOutBuf* b, unsigned char c) {
    if (b->len == b->cap) {
        b->cap = b->cap ? b->cap * 2 : 256;
        b->p = (unsigned char*)realloc(b->p, b->cap);
        if (!b->p) rt_die_msg("out of memory");
    }
    b->p[b->len++] = c;
}

static int rt_inflate_codes(RtBitReader* br, const RtHuff* lit, const RtHuff* dist, RtOutBuf* ob) {
    for (;;) {
        int sym = rt_huff_decode(br, lit);
        if (sym < 0) return 0;
        if (sym < 256) {
            rt_ob_put(ob, (unsigned char)sym);
        } else if (sym == 256) {
            return 1;
        } else if (sym <= 285) {
            int idx = sym - 257;
            int len = rt_defl_len_base[idx] + rt_br_get(br, rt_defl_len_extra[idx]);
            if (br->err) return 0;
            int dsym = rt_huff_decode(br, dist);
            if (dsym < 0 || dsym > 29) return 0;
            int d = rt_defl_dist_base[dsym] + rt_br_get(br, rt_defl_dist_extra[dsym]);
            if (br->err) return 0;
            if ((size_t)d > ob->len) return 0;
            for (int k = 0; k < len; k++) rt_ob_put(ob, ob->p[ob->len - (size_t)d]);
        } else {
            return 0;
        }
    }
}

static int rt_inflate_raw(const unsigned char* src, size_t srclen, unsigned char** out, size_t* outlen, size_t* consumed) {
    RtBitReader br;
    br.p = src; br.len = srclen; br.bitpos = 0; br.err = 0;
    RtOutBuf ob; ob.p = NULL; ob.len = 0; ob.cap = 0;
    int final = 0;
    do {
        final = rt_br_get(&br, 1);
        int type = rt_br_get(&br, 2);
        if (br.err) { free(ob.p); return 0; }
        if (type == 0) {
            rt_br_align(&br);
            if (br.bitpos / 8 + 4 > srclen) { free(ob.p); return 0; }
            unsigned int len = (unsigned int)rt_br_get(&br, 16);
            unsigned int nlen = (unsigned int)rt_br_get(&br, 16);
            if (br.err || (((len ^ 0xFFFFu) & 0xFFFFu) != nlen)) { free(ob.p); return 0; }
            for (unsigned int i = 0; i < len; i++) {
                int b = rt_br_get(&br, 8);
                if (br.err) { free(ob.p); return 0; }
                rt_ob_put(&ob, (unsigned char)b);
            }
        } else if (type == 1) {
            uint16_t ll[288], dl[32];
            for (int i = 0; i <= 143; i++) ll[i] = 8;
            for (int i = 144; i <= 255; i++) ll[i] = 9;
            for (int i = 256; i <= 279; i++) ll[i] = 7;
            for (int i = 280; i <= 287; i++) ll[i] = 8;
            for (int i = 0; i < 32; i++) dl[i] = 5;
            RtHuff lit, dist;
            rt_huff_build(&lit, ll, 288);
            rt_huff_build(&dist, dl, 32);
            if (!rt_inflate_codes(&br, &lit, &dist, &ob)) { free(ob.p); return 0; }
        } else if (type == 2) {
            int hlit = rt_br_get(&br, 5) + 257;
            int hdist = rt_br_get(&br, 5) + 1;
            int hclen = rt_br_get(&br, 4) + 4;
            if (br.err || hlit > 286 || hdist > 32) { free(ob.p); return 0; }
            static const int order[19] = {16,17,18,0,8,7,9,6,10,5,11,4,12,3,13,2,14,1,15};
            uint16_t clen[19];
            memset(clen, 0, sizeof clen);
            for (int i = 0; i < hclen; i++) clen[order[i]] = (uint16_t)rt_br_get(&br, 3);
            if (br.err) { free(ob.p); return 0; }
            RtHuff clh;
            if (rt_huff_build(&clh, clen, 19) < 0) { free(ob.p); return 0; }
            uint16_t lengths[320];
            memset(lengths, 0, sizeof lengths);
            int total = hlit + hdist;
            int i = 0;
            int bad = 0;
            while (i < total && !bad) {
                int sym = rt_huff_decode(&br, &clh);
                if (sym < 0) { bad = 1; break; }
                if (sym < 16) {
                    lengths[i++] = (uint16_t)sym;
                } else if (sym == 16) {
                    if (i == 0) { bad = 1; break; }
                    int rep = 3 + rt_br_get(&br, 2);
                    if (br.err || i + rep > total) { bad = 1; break; }
                    uint16_t prev = lengths[i - 1];
                    while (rep-- > 0) lengths[i++] = prev;
                } else if (sym == 17) {
                    int rep = 3 + rt_br_get(&br, 3);
                    if (br.err || i + rep > total) { bad = 1; break; }
                    while (rep-- > 0) lengths[i++] = 0;
                } else if (sym == 18) {
                    int rep = 11 + rt_br_get(&br, 7);
                    if (br.err || i + rep > total) { bad = 1; break; }
                    while (rep-- > 0) lengths[i++] = 0;
                } else {
                    bad = 1;
                }
            }
            if (bad || lengths[256] == 0) { free(ob.p); return 0; }
            RtHuff lit, dist;
            if (rt_huff_build(&lit, lengths, hlit) < 0) { free(ob.p); return 0; }
            if (rt_huff_build(&dist, lengths + hlit, hdist) < 0) { free(ob.p); return 0; }
            if (!rt_inflate_codes(&br, &lit, &dist, &ob)) { free(ob.p); return 0; }
        } else {
            free(ob.p);
            return 0;
        }
    } while (!final && !br.err);
    if (br.err) { free(ob.p); return 0; }
    *consumed = (br.bitpos + 7) / 8;
    *out = ob.p;
    *outlen = ob.len;
    return 1;
}

static void rt_put_le32(unsigned char* p, uint32_t v) {
    p[0] = (unsigned char)(v & 0xFF); p[1] = (unsigned char)((v >> 8) & 0xFF);
    p[2] = (unsigned char)((v >> 16) & 0xFF); p[3] = (unsigned char)((v >> 24) & 0xFF);
}
static uint32_t rt_get_le32(const unsigned char* p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}
static uint32_t rt_get_be32(const unsigned char* p) {
    return ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) | ((uint32_t)p[2] << 8) | (uint32_t)p[3];
}

static Str* rt_deflate_str(Str* in) {
    size_t dlen = 0;
    unsigned char* d = rt_deflate_raw(in->data, (size_t)in->len, &dlen);
    Str* r = rt_str_new((int64_t)dlen);
    if (dlen) memcpy(r->data, d, dlen);
    free(d);
    return r;
}
static Str* rt_inflate_str(Str* in) {
    unsigned char* out = NULL; size_t outlen = 0, consumed = 0;
    if (!rt_inflate_raw(in->data, (size_t)in->len, &out, &outlen, &consumed)) rt_die_msg("compress.inflate: corrupt deflate stream");
    Str* r = rt_str_new((int64_t)outlen);
    if (outlen) memcpy(r->data, out, outlen);
    free(out);
    return r;
}

static Str* rt_gzip_encode(Str* in) {
    size_t dlen = 0;
    unsigned char* d = rt_deflate_raw(in->data, (size_t)in->len, &dlen);
    size_t total = 10 + dlen + 8;
    unsigned char* out = (unsigned char*)malloc(total);
    if (!out) { free(d); rt_die_msg("out of memory"); }
    out[0] = 0x1f; out[1] = 0x8b; out[2] = 8; out[3] = 0;
    out[4] = out[5] = out[6] = out[7] = 0; /* MTIME = 0 for deterministic output */
    out[8] = 0; out[9] = 3; /* XFL=0, OS=Unix */
    memcpy(out + 10, d, dlen);
    rt_put_le32(out + 10 + dlen, rt_crc32_update(0, in->data, (size_t)in->len));
    rt_put_le32(out + 10 + dlen + 4, (uint32_t)((uint64_t)in->len & 0xFFFFFFFFu));
    Str* r = rt_str_new((int64_t)total);
    memcpy(r->data, out, total);
    free(out); free(d);
    return r;
}

static Str* rt_gunzip_decode(Str* in) {
    const unsigned char* p = in->data;
    size_t n = (size_t)in->len;
    if (n < 18) rt_die_msg("compress.gunzip: truncated gzip data");
    if (p[0] != 0x1f || p[1] != 0x8b) rt_die_msg("compress.gunzip: invalid gzip magic");
    if (p[2] != 8) rt_die_msg("compress.gunzip: unsupported compression method");
    unsigned char flg = p[3];
    if (flg & 0xE0) rt_die_msg("compress.gunzip: reserved header flags set");
    size_t off = 10;
    if (flg & 0x04) { /* FEXTRA */
        if (off + 2 > n) rt_die_msg("compress.gunzip: truncated gzip header");
        size_t xlen = (size_t)p[off] | ((size_t)p[off + 1] << 8);
        off += 2 + xlen;
        if (off > n) rt_die_msg("compress.gunzip: truncated gzip header");
    }
    if (flg & 0x08) { /* FNAME */
        while (off < n && p[off] != 0) off++;
        off++;
        if (off > n) rt_die_msg("compress.gunzip: truncated gzip header");
    }
    if (flg & 0x10) { /* FCOMMENT */
        while (off < n && p[off] != 0) off++;
        off++;
        if (off > n) rt_die_msg("compress.gunzip: truncated gzip header");
    }
    if (flg & 0x02) { /* FHCRC */
        off += 2;
        if (off > n) rt_die_msg("compress.gunzip: truncated gzip header");
    }
    unsigned char* out = NULL; size_t outlen = 0, consumed = 0;
    if (!rt_inflate_raw(p + off, n - off, &out, &outlen, &consumed)) rt_die_msg("compress.gunzip: corrupt deflate stream");
    if (off + consumed + 8 > n) { free(out); rt_die_msg("compress.gunzip: truncated trailer"); }
    uint32_t want_crc = rt_get_le32(p + off + consumed);
    uint32_t want_size = rt_get_le32(p + off + consumed + 4);
    uint32_t got_crc = rt_crc32_update(0, out, outlen);
    if (got_crc != want_crc) { free(out); rt_die_msg("compress.gunzip: CRC32 mismatch"); }
    if (((uint32_t)((uint64_t)outlen & 0xFFFFFFFFu)) != want_size) { free(out); rt_die_msg("compress.gunzip: length mismatch"); }
    Str* r = rt_str_new((int64_t)outlen);
    if (outlen) memcpy(r->data, out, outlen);
    free(out);
    return r;
}

static Str* rt_zlib_encode(Str* in) {
    size_t dlen = 0;
    unsigned char* d = rt_deflate_raw(in->data, (size_t)in->len, &dlen);
    size_t total = 2 + dlen + 4;
    unsigned char* out = (unsigned char*)malloc(total);
    if (!out) { free(d); rt_die_msg("out of memory"); }
    out[0] = 0x78; out[1] = 0x9c; /* CMF/FLG: deflate, 32K window, default level; FCHECK valid */
    memcpy(out + 2, d, dlen);
    uint32_t ad = rt_adler32_update(1, in->data, (size_t)in->len);
    out[2 + dlen] = (unsigned char)((ad >> 24) & 0xFF);
    out[3 + dlen] = (unsigned char)((ad >> 16) & 0xFF);
    out[4 + dlen] = (unsigned char)((ad >> 8) & 0xFF);
    out[5 + dlen] = (unsigned char)(ad & 0xFF);
    Str* r = rt_str_new((int64_t)total);
    memcpy(r->data, out, total);
    free(out); free(d);
    return r;
}

static Str* rt_unzlib_decode(Str* in) {
    const unsigned char* p = in->data;
    size_t n = (size_t)in->len;
    if (n < 6) rt_die_msg("compress.unzlib: truncated zlib data");
    unsigned int cmf = p[0], flg = p[1];
    if ((cmf & 0x0F) != 8) rt_die_msg("compress.unzlib: unsupported compression method");
    if ((cmf >> 4) > 7) rt_die_msg("compress.unzlib: invalid window size");
    if (((cmf << 8) | flg) % 31 != 0) rt_die_msg("compress.unzlib: invalid header checksum");
    if (flg & 0x20) rt_die_msg("compress.unzlib: preset dictionaries are not supported");
    unsigned char* out = NULL; size_t outlen = 0, consumed = 0;
    if (!rt_inflate_raw(p + 2, n - 2, &out, &outlen, &consumed)) rt_die_msg("compress.unzlib: corrupt deflate stream");
    if (2 + consumed + 4 > n) { free(out); rt_die_msg("compress.unzlib: truncated checksum"); }
    uint32_t want = rt_get_be32(p + 2 + consumed);
    uint32_t got = rt_adler32_update(1, out, outlen);
    if (want != got) { free(out); rt_die_msg("compress.unzlib: Adler-32 checksum mismatch"); }
    Str* r = rt_str_new((int64_t)outlen);
    if (outlen) memcpy(r->data, out, outlen);
    free(out);
    return r;
}
`
