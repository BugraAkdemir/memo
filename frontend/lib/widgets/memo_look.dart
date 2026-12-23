import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/theme.dart';
import '../providers/settings_provider.dart';

/// What [MemoLook] hands to MaterialApp.
class MemoLookData {
  const MemoLookData({
    required this.light,
    required this.dark,
    required this.mode,
    required this.brightness,
    required this.textScale,
  });

  final ThemeData light;
  final ThemeData dark;
  final ThemeMode mode;

  /// [mode] with "follow the system" already resolved.
  final Brightness brightness;
  final double textScale;
}

/// Keeps [MemoTheme] in step with the person's choices (Settings › Appearance
/// and light/dark/system) and rebuilds everything below when they change.
class MemoLook extends ConsumerStatefulWidget {
  const MemoLook({super.key, required this.builder});

  final Widget Function(BuildContext context, MemoLookData look) builder;

  @override
  ConsumerState<MemoLook> createState() => _MemoLookState();
}

class _MemoLookState extends ConsumerState<MemoLook> {
  /// Colours and radii are read from MemoTheme's static getters all over the
  /// app, and a widget with no other reason to rebuild would keep the old
  /// ones. Marking the elements leaves their state alone: drafts, open dialogs
  /// and scroll positions stay, which a new key on the app would throw away.
  void _rebuildEverything() {
    void visit(Element element) {
      element.markNeedsBuild();
      element.visitChildren(visit);
    }

    (context as Element).visitChildren(visit);
  }

  @override
  Widget build(BuildContext context) {
    final mode = switch (ref.watch(themeModeProvider)) {
      'light' => ThemeMode.light,
      'dark' => ThemeMode.dark,
      _ => ThemeMode.system,
    };
    final brightness = switch (mode) {
      ThemeMode.light => Brightness.light,
      ThemeMode.dark => Brightness.dark,
      ThemeMode.system => MediaQuery.platformBrightnessOf(context),
    };
    final appearance = ref.watch(appearanceProvider);
    if (MemoTheme.activate(appearance, brightness)) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _rebuildEverything();
      });
    }
    return widget.builder(
      context,
      MemoLookData(
        light: MemoTheme.themeData,
        dark: MemoTheme.darkThemeData,
        mode: mode,
        brightness: brightness,
        textScale: appearance.textScale,
      ),
    );
  }
}
