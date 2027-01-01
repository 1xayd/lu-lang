/* Minimal MPC declarations for compile-checking GCC plugin headers only. */
#ifndef LU_STUB_MPC_H
#define LU_STUB_MPC_H
#include "mpfr.h"
typedef struct { mpfr_t re; mpfr_t im; } __mpc_struct;
typedef __mpc_struct mpc_t[1];
typedef __mpc_struct *mpc_ptr;
typedef const __mpc_struct *mpc_srcptr;
#endif
