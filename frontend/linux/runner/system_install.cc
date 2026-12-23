#include "system_install.h"

gboolean part_of_system() {
  g_autofree gchar* program = g_file_read_link("/proc/self/exe", nullptr);
  if (program == nullptr) return FALSE;
  g_autofree gchar* folder = g_path_get_dirname(program);
  g_autofree gchar* marker =
      g_build_filename(folder, "updated-by-system", nullptr);
  return g_file_test(marker, G_FILE_TEST_EXISTS);
}
