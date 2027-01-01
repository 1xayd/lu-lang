/* lu_opt_plugin.cc - Lu-specific GCC plugin (prototype)
 *
 * This is a real GCC plugin: it registers the `lu_optimize` attribute that
 * Lu-generated C puts on Lu functions (when compiled with -DLU_PLUGIN) and
 * installs a GIMPLE pass right after GCC's loop initialization (loopinit).
 *
 * The pass finds loops in functions marked `lu_optimize` and feeds GCC's
 * loop optimizer Lu-specific hints:
 *   - innermost loops up to a configurable basic-block size get a preferred
 *     unroll factor (default 16, or 0 to leave GCC's heuristic alone);
 *   - loops get force_vectorize so the vectorizer tries harder on Lu loops;
 *   - loops above the size limit are left untouched to avoid code bloat.
 *
 * Plugin arguments (via -fplugin-arg-lu_opt-KEY=VALUE):
 *   verbose=1       print a summary of hinted functions/loops to stderr
 *   unroll=N        preferred unroll factor for small innermost loops (0=off)
 *   max_nodes=N     only hint loops with <= N basic blocks (default 8)
 *   vectorize=0|1   set loop->force_vectorize (default 1)
 *
 * Build: see plugin/Makefile and plugin/README.md.
 */

#include <gcc-plugin.h>
#include <plugin-version.h>
#include <tree.h>
#include <tree-pass.h>
#include <context.h>
#include <function.h>
#include <cfgloop.h>
#include <gimple.h>
#include <gimple-iterator.h>
#include <stringpool.h>
#include <attribs.h>
#include <diagnostic-core.h>

#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifdef _WIN32
__declspec(dllexport)
#endif
int plugin_is_GPL_compatible;

static const char *const lu_plugin_name = "lu_opt";

/* Configurable pass parameters (plugin arguments).  */
static bool lu_verbose = false;
static unsigned short lu_unroll = 16;
static unsigned lu_max_nodes = 8;
static bool lu_vectorize = true;

/* Simple counters for the optional summary.  */
static unsigned lu_marked_functions = 0;
static unsigned lu_hinted_loops = 0;

/* ---------------- lu_optimize attribute ---------------- */

static tree
handle_lu_optimize_attribute (tree *node, tree name, tree args,
                              int flags, bool *no_add_attrs)
{
  (void) name;
  (void) args;
  (void) flags;

  if (TREE_CODE (*node) != FUNCTION_DECL)
    *no_add_attrs = true;

  return NULL_TREE;
}

static const struct attribute_spec lu_optimize_attr = {
  "lu_optimize",   /* name */
  0,               /* min_length */
  0,               /* max_length */
  false,           /* decl_required */
  false,           /* type_required */
  false,           /* function_type_required */
  false,           /* affects_type_identity */
  handle_lu_optimize_attribute,
  NULL             /* exclude */
};

static void
lu_register_attributes (void *event_data, void *data)
{
  (void) event_data;
  (void) data;
  register_attribute (&lu_optimize_attr);
}

/* ---------------- GIMPLE loop-hint pass ---------------- */

namespace {

const pass_data lu_opt_pass_data = {
  GIMPLE_PASS,                  /* type */
  "lu_opt",                     /* name */
  OPTGROUP_NONE,                /* optinfo_flags */
  TV_NONE,                      /* tv_id */
  PROP_cfg | PROP_loops,        /* properties_required */
  PROP_loops,                   /* properties_provided */
  0,                            /* properties_destroyed */
  0,                            /* todo_flags_start */
  0                             /* todo_flags_finish */
};

class lu_opt_pass : public gimple_opt_pass
{
public:
  lu_opt_pass (gcc::context *ctxt)
    : gimple_opt_pass (lu_opt_pass_data, ctxt)
  {}

  bool gate (function *fun) override
  {
    if (!fun || !fun->decl)
      return false;
    return lookup_attribute ("lu_optimize", DECL_ATTRIBUTES (fun->decl))
           != NULL_TREE;
  }

  unsigned int execute (function *fun) override
  {
    if (!fun || !fun->decl)
      return 0;

    unsigned nloops = number_of_loops (fun);
    if (nloops <= 1)
      return 0;

    lu_marked_functions++;
    unsigned hinted_here = 0;

    for (unsigned i = 1; i < nloops; i++)
      {
        class loop *loop = get_loop (fun, i);
        if (!loop)
          continue;

        /* Do not touch huge loops: hinting those causes code bloat.  */
        if (loop->num_nodes > lu_max_nodes)
          continue;

        bool changed = false;

        /* Unroll only innermost loops; outer loops inherit the effect and
           unrolling them too would multiply code size.  */
        if (lu_unroll > 0 && loop->inner == NULL)
          {
            loop->unroll = lu_unroll;
            changed = true;
          }

        if (lu_vectorize && !loop->force_vectorize)
          {
            loop->force_vectorize = 1;
            changed = true;
          }

        if (changed)
          {
            hinted_here++;
            lu_hinted_loops++;
          }
      }

    if (lu_verbose && hinted_here > 0)
      {
        const char *fname = "?";
        if (DECL_NAME (fun->decl))
          fname = IDENTIFIER_POINTER (DECL_NAME (fun->decl));
        fprintf (stderr,
                 "lu_opt: %s: hinted %u loop(s) (unroll=%u, vectorize=%u)\n",
                 fname, hinted_here, (unsigned) lu_unroll,
                 (unsigned) lu_vectorize);
      }

    return 0;
  }
};

} // namespace

/* ---------------- plugin registration ---------------- */

static const struct plugin_info lu_plugin_info = {
  "0.1-prototype",
  "Lu-specific loop optimization hints (lu_optimize attribute + GIMPLE pass)"
};

static bool
parse_bool_arg (const char *value, bool fallback)
{
  if (!value)
    return fallback;
  if (strcmp (value, "0") == 0 || strcmp (value, "false") == 0
      || strcmp (value, "off") == 0)
    return false;
  if (strcmp (value, "1") == 0 || strcmp (value, "true") == 0
      || strcmp (value, "on") == 0)
    return true;
  return fallback;
}

#ifdef _WIN32
__declspec(dllexport)
#endif
int
plugin_init (struct plugin_name_args *plugin_info,
             struct plugin_gcc_version *version)
{
  if (!plugin_default_version_check (version, &gcc_version))
    return 1;

  /* Parse -fplugin-arg-lu_opt-KEY=VALUE arguments.  */
  for (int i = 0; i < plugin_info->argc; i++)
    {
      const char *key = plugin_info->argv[i].key;
      const char *val = plugin_info->argv[i].value;
      if (!key)
        continue;

      if (strcmp (key, "verbose") == 0)
        lu_verbose = parse_bool_arg (val, true);
      else if (strcmp (key, "unroll") == 0 && val)
        {
          unsigned long v = strtoul (val, NULL, 10);
          if (v > USHRT_MAX)
            v = USHRT_MAX;
          lu_unroll = (unsigned short) v;
        }
      else if (strcmp (key, "max_nodes") == 0 && val)
        {
          unsigned long v = strtoul (val, NULL, 10);
          lu_max_nodes = v > 0 ? (unsigned) v : 1;
        }
      else if (strcmp (key, "vectorize") == 0)
        lu_vectorize = parse_bool_arg (val, true);
      else
        fprintf (stderr, "lu_opt: ignoring unknown plugin argument '%s'\n",
                 key);
    }

  register_callback (lu_plugin_name, PLUGIN_INFO, NULL,
                     const_cast<struct plugin_info *> (&lu_plugin_info));
  register_callback (lu_plugin_name, PLUGIN_ATTRIBUTES,
                     lu_register_attributes, NULL);

  struct register_pass_info pass_info;
  pass_info.pass = new lu_opt_pass (g);
  pass_info.reference_pass_name = "loopinit";
  pass_info.ref_pass_instance_number = 1;
  pass_info.pos_op = PASS_POS_INSERT_AFTER;
  register_callback (lu_plugin_name, PLUGIN_PASS_MANAGER_SETUP, NULL,
                     &pass_info);

  return 0;
}
