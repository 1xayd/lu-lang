# Build the Lu GCC plugin prototype.
#
# On GNU/Linux/macOS a normal GCC (built with plugin support, which is the
# default for distro GCC) can load the resulting lu_opt.so:
#
#   make -C plugin
#   gcc -fplugin=$PWD/plugin/lu_opt.so -DLU_PLUGIN=1 ...
#
# On Windows/MinGW, cc1.exe does not export symbols to plugins, so a plugin
# using the GCC API cannot be loaded there.  `make check-object` still compiles
# the plugin source against the installed GCC plugin headers (using the
# minimal stub headers in plugin/stubs) to validate the API usage.

GCC ?= gcc
GXX ?= g++
PLUGIN_DIR := $(shell $(GCC) -print-file-name=plugin)
PLUGIN_INC := $(PLUGIN_DIR)/include
SRC := lu_opt_plugin.cc
CXXFLAGS := -O2 -fPIC -fno-rtti -fno-exceptions -std=gnu++17 -Wall -Wextra -I$(PLUGIN_INC)
# Old plugin headers need GMP/MPFR/MPC headers even though this plugin does
# not call those libraries.  Distro packages provide them; on Windows we use
# the stubs in stubs/.
ifeq ($(OS),Windows_NT)
  PLUGIN_TARGET := lu_opt.dll
  CXXFLAGS += -I stubs
  # GCC on Windows requires the cc1.exe import library (ships with MSYS2's
  # mingw-w64-*-gcc-plugin package). Plain WinLibs builds do not provide it.
  PLUGIN_LIBS := "$(PLUGIN_DIR)/cc1.exe.a" -static -static-libgcc -static-libstdc++
else
  PLUGIN_TARGET := lu_opt.so
  PLUGIN_LIBS :=
endif

.PHONY: all check-object clean

all: $(PLUGIN_TARGET)

$(PLUGIN_TARGET): $(SRC) stubs/gmp.h stubs/mpfr.h stubs/mpc.h
	$(GXX) $(CXXFLAGS) -shared $(SRC) -o $@ $(PLUGIN_LIBS)

# Compile only (works on Windows/MinGW too; produces lu_opt_plugin.o).
check-object: $(SRC) stubs/gmp.h stubs/mpfr.h stubs/mpc.h
	$(GXX) $(CXXFLAGS) -c $(SRC) -o lu_opt_plugin.o

clean:
	rm -f lu_opt_plugin.o lu_opt.so lu_opt.dll
