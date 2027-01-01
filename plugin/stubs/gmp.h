/* Minimal GMP declarations used only to compile GCC plugin headers on hosts
   that ship gcc plugin headers without the GMP/MPFR/MPC development headers.
   The Lu plugin itself never calls GMP. */
#ifndef LU_STUB_GMP_H
#define LU_STUB_GMP_H
#ifdef __cplusplus
extern "C" {
#endif
typedef unsigned long mp_limb_t;
typedef long mp_size_t;
typedef unsigned long mp_bitcnt_t;
typedef struct { int _mp_alloc; int _mp_size; mp_limb_t *_mp_d; } __mpz_struct;
typedef __mpz_struct mpz_t[1];
typedef __mpz_struct *mpz_ptr;
typedef const __mpz_struct *mpz_srcptr;
void mpz_init (mpz_ptr);
void mpz_clear (mpz_ptr);
#ifdef __cplusplus
}
#endif
#endif
