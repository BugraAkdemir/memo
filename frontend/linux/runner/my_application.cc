#include "my_application.h"

#include <flutter_linux/flutter_linux.h>
#ifdef GDK_WINDOWING_X11
#include <gdk/gdkx.h>
#endif

#include "flutter/generated_plugin_registrant.h"
#include "gtk_clipboard_log_filter.h"
#include "system_install.h"

#include <math.h>
#include <string.h>

#include "desktop_multi_window/desktop_multi_window_plugin.h"

struct _MyApplication {
  GtkApplication parent_instance;
  char** dart_entrypoint_arguments;
  FlMethodChannel* desktop_channel;  // to lib/core/desktop_link.dart
};

G_DEFINE_TYPE(MyApplication, my_application, GTK_TYPE_APPLICATION)

// Restricts the desktop mascot's *input* region (what actually receives
// clicks/drags) to a rough ellipse over the character instead of the whole
// window — the transparent margin around it, and the status bubble area
// below it (mascot_window.dart's _StatusBubble, display-only), stop
// swallowing clicks meant for whatever is behind them. The ellipse is
// sized against the top 132x148 "pet area" only (mascot_window.dart's
// _petAreaSize) — the window itself is taller to fit the bubble below, but
// that extra height starts past this shape entirely, so growing the bubble
// never requires touching these numbers. Only takes effect on X11/XWayland
// (main() forces GDK_BACKEND=x11 for exactly this and the always-on-top
// fix — see that comment); gdk_window_input_shape_combine_region has no
// native-Wayland equivalent either, so this silently no-ops there instead
// of erroring. Built from horizontal bands rather than one shape call
// because cairo_region_t is fundamentally rectangle-based — this is the
// standard way to approximate a curve with one.
static void set_mascot_input_shape(GtkWindow* window) {
  GdkWindow* gdk_win = gtk_widget_get_window(GTK_WIDGET(window));
  if (gdk_win == nullptr) return;

  const double cx = 66.0, cy = 78.0, rx = 54.0, ry = 62.0;
  const int bands = 48;
  cairo_region_t* region = cairo_region_create();
  for (int i = 0; i < bands; i++) {
    double y0 = -ry + (2.0 * ry * i) / bands;
    double y1 = -ry + (2.0 * ry * (i + 1)) / bands;
    double ymid = (y0 + y1) / 2.0;
    double frac = 1.0 - (ymid * ymid) / (ry * ry);
    if (frac < 0) continue;
    double halfw = rx * sqrt(frac);
    cairo_rectangle_int_t rect;
    rect.x = static_cast<int>(cx - halfw);
    rect.y = static_cast<int>(cy + y0);
    rect.width = static_cast<int>(2 * halfw);
    rect.height = static_cast<int>(y1 - y0) + 1;
    cairo_region_union_rectangle(region, &rect);
  }
  // The hover-close button (mascot_window.dart's _CloseButton) sits in the
  // top-right corner, outside the ellipse above — without this, hovering
  // or clicking it would never reach Flutter at all, since a shaped
  // window has no input surface outside the shape to begin with.
  cairo_rectangle_int_t close_button_corner = {100, 0, 32, 30};
  cairo_region_union_rectangle(region, &close_button_corner);

  gdk_window_input_shape_combine_region(gdk_win, region, 0, 0);
  cairo_region_destroy(region);
}

// The argument that names the chat to show: `memo gui --chat ID`.
static const char kChatArgument[] = "--chat=";

// A second start of a Memo that runs once has a chat to show: the window that
// is open shows it.
static void open_chat_cb(GSimpleAction* action, GVariant* chat, gpointer data) {
  MyApplication* self = MY_APPLICATION(data);
  if (self->desktop_channel == nullptr) return;
  g_autoptr(FlValue) id = fl_value_new_string(g_variant_get_string(chat, nullptr));
  fl_method_channel_invoke_method(self->desktop_channel, "openChat", id,
                                  nullptr, nullptr, nullptr);
}

// A first size that leaves the rest of the desktop visible on a small screen.
static void set_first_size(GtkWindow* window) {
  int width = 1280, height = 800;
  GdkDisplay* display = gtk_widget_get_display(GTK_WIDGET(window));
  GdkMonitor* monitor = gdk_display_get_primary_monitor(display);
  if (monitor == nullptr) monitor = gdk_display_get_monitor(display, 0);
  if (monitor != nullptr) {
    GdkRectangle screen;
    gdk_monitor_get_geometry(monitor, &screen);
    width = MIN(width, screen.width * 84 / 100);
    height = MIN(height, screen.height * 80 / 100);
  }
  gtk_window_set_default_size(window, width, height);
}

// Called when first Flutter frame received.
static void first_frame_cb(MyApplication* self, FlView* view) {
  gtk_widget_show(gtk_widget_get_toplevel(GTK_WIDGET(view)));
}

// Implements GApplication::activate.
static void my_application_activate(GApplication* application) {
  MyApplication* self = MY_APPLICATION(application);
  // Started again while it runs (only a Memo of the system runs once).
  GList* open = gtk_application_get_windows(GTK_APPLICATION(application));
  if (open != nullptr) {
    gtk_window_present(GTK_WINDOW(open->data));
    return;
  }
  GtkWindow* window =
      GTK_WINDOW(gtk_application_window_new(GTK_APPLICATION(application)));

  // Use a header bar when running in GNOME as this is the common style used
  // by applications and is the setup most users will be using (e.g. Ubuntu
  // desktop).
  // If running on X and not using GNOME then just use a traditional title bar
  // in case the window manager does more exotic layout, e.g. tiling.
  // If running on Wayland assume the header bar will work (may need changing
  // if future cases occur).
  // The desktop that brought Memo draws the frame of its windows itself.
  gboolean use_header_bar = !part_of_system();
#ifdef GDK_WINDOWING_X11
  GdkScreen* screen = gtk_window_get_screen(window);
  if (GDK_IS_X11_SCREEN(screen)) {
    const gchar* wm_name = gdk_x11_screen_get_window_manager_name(screen);
    if (g_strcmp0(wm_name, "GNOME Shell") != 0) {
      use_header_bar = FALSE;
    }
  }
#endif
  if (use_header_bar) {
    GtkHeaderBar* header_bar = GTK_HEADER_BAR(gtk_header_bar_new());
    gtk_widget_show(GTK_WIDGET(header_bar));
    gtk_header_bar_set_title(header_bar, "Memo");
    gtk_header_bar_set_show_close_button(header_bar, TRUE);
    gtk_window_set_titlebar(window, GTK_WIDGET(header_bar));
  } else {
    gtk_window_set_title(window, "Memo");
  }

  // Set app icon from bundle directory
  g_autofree gchar* exe_path = g_file_read_link("/proc/self/exe", NULL);
  if (exe_path != NULL) {
    g_autofree gchar* exe_dir = g_path_get_dirname(exe_path);
    g_autofree gchar* icon_path = g_build_filename(exe_dir, "icon.png", NULL);
    if (g_file_test(icon_path, G_FILE_TEST_EXISTS)) {
      gtk_window_set_icon_from_file(window, icon_path, NULL);
    }
  }

  if (part_of_system()) {
    set_first_size(window);
  } else {
    gtk_window_set_default_size(window, 1280, 720);
  }

  g_autoptr(FlDartProject) project = fl_dart_project_new();
  fl_dart_project_set_dart_entrypoint_arguments(
      project, self->dart_entrypoint_arguments);

  FlView* view = fl_view_new(project);
  GdkRGBA background_color;
  // Light base so the Glass Light theme's BackdropFilter samples a light
  // backdrop (a black clear colour made frosted surfaces render dark gray).
  // Opaque dark theme paints over this fully, save a brief startup frame.
  gdk_rgba_parse(&background_color, "#F2EDE6");
  fl_view_set_background_color(view, &background_color);
  gtk_widget_show(GTK_WIDGET(view));
  gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));

  // Show the window when Flutter renders.
  // Requires the view to be realized so we can start rendering.
  g_signal_connect_swapped(view, "first-frame", G_CALLBACK(first_frame_cb),
                           self);
  gtk_widget_realize(GTK_WIDGET(view));

  fl_register_plugins(FL_PLUGIN_REGISTRY(view));

  g_autoptr(FlStandardMethodCodec) codec = fl_standard_method_codec_new();
  self->desktop_channel = fl_method_channel_new(
      fl_engine_get_binary_messenger(fl_view_get_engine(view)), "memo/desktop",
      FL_METHOD_CODEC(codec));

  // Registers every plugin (window_manager included) for the desktop
  // mascot's window too — desktop_multi_window gives each sub-window its
  // own Flutter engine, so nothing is registered for it automatically.
  // Also clears its FlView to fully transparent, which — unlike the GTK
  // window's own alpha visual — isn't subject to the realize-before-set
  // constraint documented in third_party/README.md, so it's fine to do
  // here rather than in the vendored patch.
  desktop_multi_window_plugin_set_window_created_callback(
      [](FlPluginRegistry* registry) {
        fl_register_plugins(registry);
        GdkRGBA transparent;
        gdk_rgba_parse(&transparent, "#000000");
        transparent.alpha = 0;
        fl_view_set_background_color(FL_VIEW(registry), &transparent);
        GtkWidget* toplevel = gtk_widget_get_toplevel(GTK_WIDGET(FL_VIEW(registry)));
        set_mascot_input_shape(GTK_WINDOW(toplevel));
      });

  gtk_widget_grab_focus(GTK_WIDGET(view));
}

// Implements GApplication::local_command_line.
static gboolean my_application_local_command_line(GApplication* application,
                                                  gchar*** arguments,
                                                  int* exit_status) {
  MyApplication* self = MY_APPLICATION(application);
  // Strip out the first argument as it is the binary name.
  self->dart_entrypoint_arguments = g_strdupv(*arguments + 1);

  g_autoptr(GError) error = nullptr;
  if (!g_application_register(application, nullptr, &error)) {
    g_warning("Failed to register: %s", error->message);
    *exit_status = 1;
    return TRUE;
  }

  if (g_application_get_is_remote(application)) {
    for (char** argument = self->dart_entrypoint_arguments;
         *argument != nullptr; argument++) {
      if (g_str_has_prefix(*argument, kChatArgument)) {
        g_action_group_activate_action(
            G_ACTION_GROUP(application), "open-chat",
            g_variant_new_string(*argument + strlen(kChatArgument)));
      }
    }
  }
  g_application_activate(application);
  *exit_status = 0;

  return TRUE;
}

// Implements GApplication::startup.
static void my_application_startup(GApplication* application) {
  G_APPLICATION_CLASS(my_application_parent_class)->startup(application);

  g_autoptr(GSimpleAction) open_chat =
      g_simple_action_new("open-chat", G_VARIANT_TYPE_STRING);
  g_signal_connect(open_chat, "activate", G_CALLBACK(open_chat_cb), application);
  g_action_map_add_action(G_ACTION_MAP(application), G_ACTION(open_chat));
}

// Implements GApplication::shutdown.
static void my_application_shutdown(GApplication* application) {
  // MyApplication* self = MY_APPLICATION(object);

  // Perform any actions required at application shutdown.

  G_APPLICATION_CLASS(my_application_parent_class)->shutdown(application);
}

// Implements GObject::dispose.
static void my_application_dispose(GObject* object) {
  MyApplication* self = MY_APPLICATION(object);
  g_clear_pointer(&self->dart_entrypoint_arguments, g_strfreev);
  g_clear_object(&self->desktop_channel);
  G_OBJECT_CLASS(my_application_parent_class)->dispose(object);
}

static void my_application_class_init(MyApplicationClass* klass) {
  G_APPLICATION_CLASS(klass)->activate = my_application_activate;
  G_APPLICATION_CLASS(klass)->local_command_line =
      my_application_local_command_line;
  G_APPLICATION_CLASS(klass)->startup = my_application_startup;
  G_APPLICATION_CLASS(klass)->shutdown = my_application_shutdown;
  G_OBJECT_CLASS(klass)->dispose = my_application_dispose;
}

static void my_application_init(MyApplication* self) {}

MyApplication* my_application_new() {
  // Set the program name to the application ID, which helps various systems
  // like GTK and desktop environments map this running application to its
  // corresponding .desktop file. This ensures better integration by allowing
  // the application to be recognized beyond its binary name.
  g_set_prgname(APPLICATION_ID);
  install_gtk_clipboard_log_filter();

  // A Memo of the system has one window: started again, it comes to the front.
  // Any other Memo may run several times beside each other.
  GApplicationFlags flags = part_of_system() ? static_cast<GApplicationFlags>(0)
                                             : G_APPLICATION_NON_UNIQUE;
  return MY_APPLICATION(g_object_new(my_application_get_type(),
                                     "application-id", APPLICATION_ID, "flags",
                                     flags, nullptr));
}
