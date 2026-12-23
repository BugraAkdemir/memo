import 'dart:ui';

import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'core/desktop_link.dart';
import 'core/l10n.dart';
import 'core/local_session_state.dart';
import 'core/notification_service.dart';
import 'core/pairing_link.dart';
import 'core/scope_restart.dart';
import 'core/startup_timing.dart';
import 'core/theme.dart';
import 'core/tray_controller.dart';
import 'providers/settings_provider.dart';
import 'screens/app_shell.dart';
import 'widgets/mascot_window.dart';
import 'widgets/memo_look.dart';

void main(List<String> args) async {
  // The tray's "Desktop mascot" item spawns this as a second, same-process
  // window via desktop_multi_window (see tray_controller.dart), which
  // passes 'multi_window' as this entrypoint's first argument for any
  // window it creates — see mascot_window.dart's doc comment.
  if (isMascotSubWindow(args)) {
    return runMascotWindow();
  }
  readDesktopArguments(args);

  StartupTiming.instance.mark('dart_main');
  WidgetsFlutterBinding.ensureInitialized();
  GoogleFonts.config.allowRuntimeFetching = false;
  StartupTiming.instance.mark('binding_initialized');

  // A ConsumerStatefulWidget's Element can go defunct (torn down mid-
  // navigation/rebuild) at the exact moment an autoDispose
  // StateNotifierProvider it was watching notifies a state update —
  // Riverpod wraps each listener's callback in its own zone-guarded call
  // (ProviderElementBase._notifyListeners -> Zone.runBinaryGuarded) so one
  // broken listener can't corrupt the whole notification chain, but that
  // also means the resulting "_lifecycleState != _ElementLifecycle.defunct"
  // assertion in Element.markNeedsBuild surfaces here, as an unhandled zone
  // error — no try/catch around the notifier's own state update can ever
  // catch it, since it isn't thrown synchronously into that call. Confirmed
  // live (WhatsAppStatusNotifier's periodic status poll, seen firing this
  // repeatedly): harmless — the app keeps running correctly and the poll
  // keeps working either way — but it floods the console. Filtered here by
  // matching the specific assertion text, rather than "fixed" in the
  // notifier itself, since the actual race is a Flutter/Riverpod
  // framework-timing interaction that app code doesn't control. Anything
  // else still gets Flutter's normal error reporting.
  PlatformDispatcher.instance.onError = (Object error, StackTrace stack) {
    if (error.toString().contains('_lifecycleState != _ElementLifecycle.defunct')) {
      return true; // handled — swallow, don't print
    }
    return false; // not ours — let Flutter's default handling report it
  };

  final prefs = await SharedPreferences.getInstance();
  StartupTiming.instance.mark('prefs_ready');
  if (kIsWeb) {
    // The QR code of "Use Memo on your phone", opened by the phone's camera.
    final link = PairingLink.parse(Uri.base.toString());
    if (link.token.isNotEmpty) await applyPairingToken(prefs, link.token);
  }
  // Mobile only, and a no-op elsewhere — NotificationService.init() checks
  // notificationsSupported itself, so this costs desktop and web a single
  // boolean. Before runApp so a reminder tapped from the notification
  // shade has a fully initialized plugin to report itself to.
  await NotificationService.init();
  StartupTiming.instance.mark('notifications_ready');
  StartupTiming.instance.mark('run_app');
  runApp(MemoRoot(prefs: prefs));
}

/// Owns the [ProviderScope]. Keyed by [scopeEpoch] so the mobile connect flow
/// can rebuild every provider against a freshly saved server address without
/// quitting the app (see core/scope_restart.dart). Nothing else touches the
/// epoch, so on desktop and web this is a plain ProviderScope.
class MemoRoot extends StatelessWidget {
  const MemoRoot({super.key, required this.prefs});

  final SharedPreferences prefs;

  @override
  Widget build(BuildContext context) {
    return ValueListenableBuilder<int>(
      valueListenable: scopeEpoch,
      builder: (context, epoch, _) => ProviderScope(
        key: ValueKey(epoch),
        overrides: [
          prefsProvider.overrideWithValue(prefs),
        ],
        child: const MemoApp(),
      ),
    );
  }
}

class MemoApp extends ConsumerWidget {
  const MemoApp({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    L10n.setLocale(ref.watch(localeProvider));

    return MemoLook(
      builder: (context, look) {
        final iconBrightness = look.brightness == Brightness.dark
            ? Brightness.light
            : Brightness.dark;
        // Status bar / navigation bar styling on Android. Ported from the
        // retired mobile client, but theme-aware rather than a fixed dark
        // style set once in main(). AnnotatedRegion re-applies it whenever the
        // resolved brightness or the colours change, including a live
        // system-theme switch. A harmless no-op off Android.
        return AnnotatedRegion<SystemUiOverlayStyle>(
          value: SystemUiOverlayStyle(
            statusBarColor: Colors.transparent,
            statusBarIconBrightness: iconBrightness,
            statusBarBrightness: look.brightness,
            systemNavigationBarColor: MemoTheme.colors.bgApp,
            systemNavigationBarIconBrightness: iconBrightness,
          ),
          child: TrayController(
            child: MaterialApp(
              navigatorKey: trayNavigatorKey,
              title: 'Memo',
              debugShowCheckedModeBanner: false,
              theme: look.light,
              darkTheme: look.dark,
              themeMode: look.mode,
              builder: (context, child) {
                final media = MediaQuery.of(context);
                return MediaQuery(
                  // On top of the size set in the system, not instead of it.
                  data: media.copyWith(
                    textScaler: TextScaler.linear(
                      media.textScaler.scale(100) / 100 * look.textScale,
                    ),
                  ),
                  child: child ?? const SizedBox.shrink(),
                );
              },
              home: AppShell(),
            ),
          ),
        );
      },
    );
  }
}
