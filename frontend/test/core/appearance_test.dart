import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/local_session_state.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/providers/settings_provider.dart';

Future<ProviderContainer> _container([Map<String, Object> saved = const {}]) async {
  SharedPreferences.setMockInitialValues(saved);
  final prefs = await SharedPreferences.getInstance();
  final container = ProviderContainer(
    overrides: [prefsProvider.overrideWithValue(prefs)],
  );
  addTearDown(container.dispose);
  return container;
}

void main() {
  tearDown(() => MemoTheme.activate(const Appearance(), Brightness.light));

  test('nothing saved = the look Memo always had', () async {
    final container = await _container();
    final appearance = container.read(appearanceProvider);
    expect(appearance, const Appearance());
    expect(appearance.effectivePalette, MemoPalette.bronze);
  });

  test('a choice survives a restart', () async {
    final container = await _container();
    final notifier = container.read(appearanceProvider.notifier);
    await notifier.setDesign(MemoDesign.page);
    await notifier.setPalette(MemoPalette.ocean);
    await notifier.setTextScale(1.15);

    final prefs = container.read(prefsProvider);
    expect(
      AppearanceNotifier(prefs).state,
      const Appearance(
        design: MemoDesign.page,
        palette: MemoPalette.ocean,
        textScale: 1.15,
      ),
    );

    await notifier.reset();
    expect(AppearanceNotifier(prefs).state, const Appearance());
  });

  test('values of a newer or damaged version fall back instead of failing', () async {
    final container = await _container({
      'memo_design': 'hologram',
      'memo_palette': 'ultraviolet',
      'memo_text_scale': 7.5,
    });
    expect(container.read(appearanceProvider), const Appearance());
  });

  test('a design brings its own colours until the person picks some', () {
    expect(const Appearance(design: MemoDesign.console).effectivePalette, MemoPalette.forest);
    const own = Appearance(design: MemoDesign.page, palette: MemoPalette.rose);
    expect(own.withDesign(MemoDesign.console).effectivePalette, MemoPalette.rose);
    expect(own.withPalette(null).effectivePalette, MemoPalette.graphite);
  });

  test('the look belongs to the device, not to the server it talks to', () {
    for (final key in ['memo_design', 'memo_palette', 'memo_text_scale']) {
      expect(serverCoupledPrefsKeys, isNot(contains(key)));
    }
  });

  test('activating a look switches the static tokens and reports the change once', () {
    MemoTheme.activate(const Appearance(), Brightness.light);
    final before = MemoTheme.accent;
    final revision = MemoTheme.revision;
    const studio = Appearance(design: MemoDesign.studio);
    expect(MemoTheme.activate(studio, Brightness.dark), isTrue);
    expect(MemoTheme.activate(studio, Brightness.dark), isFalse);
    expect(MemoTheme.revision, revision + 1);
    expect(MemoTheme.accent, isNot(before));
    expect(MemoTheme.accent, MemoTheme.dark.accent);
    expect(MemoTheme.radiusMd, 6);
    expect(MemoTheme.shadowLg, isEmpty);
    // The same object while nothing changes: MaterialApp animates otherwise.
    expect(identical(MemoTheme.darkThemeData, MemoTheme.darkThemeData), isTrue);
    expect(MemoTheme.darkThemeData.extension<ThemeColors>()!.accent, MemoTheme.accent);
  });
}
