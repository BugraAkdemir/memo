import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/providers/settings_provider.dart';
import 'package:memo_flutter/widgets/settings/design_preview.dart';
import 'package:memo_flutter/widgets/settings/tabs/appearance_tab.dart';

void main() {
  tearDown(() => MemoTheme.activate(const Appearance(), Brightness.light));

  Future<ProviderContainer> pump(
    WidgetTester tester, {
    Size size = const Size(820, 900),
    double textScale = 1,
  }) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    SharedPreferences.setMockInitialValues({});
    final prefs = await SharedPreferences.getInstance();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [prefsProvider.overrideWithValue(prefs)],
        child: MaterialApp(
          theme: MemoTheme.themeData,
          builder: (context, child) => MediaQuery(
            data: MediaQuery.of(context)
                .copyWith(textScaler: TextScaler.linear(textScale)),
            child: child!,
          ),
          home: const Scaffold(body: AppearanceTab()),
        ),
      ),
    );
    await tester.pump();
    return ProviderScope.containerOf(tester.element(find.byType(AppearanceTab)));
  }

  testWidgets('every design is offered with its drawing, and one tap switches', (tester) async {
    final container = await pump(tester);
    expect(find.byType(DesignPreview), findsNWidgets(MemoDesign.values.length));
    expect(find.byKey(const Key('appearance_reset')), findsNothing);

    await tester.tap(find.byKey(const Key('design_console')));
    await tester.pump();
    expect(container.read(appearanceProvider).design, MemoDesign.console);

    await tester.tap(find.byKey(const Key('appearance_reset')));
    await tester.pump();
    expect(container.read(appearanceProvider), const Appearance());
  });

  testWidgets('colour, brightness and text size are set from the same place', (tester) async {
    final container = await pump(tester, size: const Size(820, 1600));
    await tester.tap(find.byKey(const Key('palette_ocean')));
    await tester.tap(find.byKey(const Key('choice_dark')));
    await tester.tap(find.byKey(const Key('choice_1.15')));
    await tester.pump();
    expect(container.read(appearanceProvider).palette, MemoPalette.ocean);
    expect(container.read(appearanceProvider).textScale, 1.15);
    expect(container.read(themeModeProvider), 'dark');

    await tester.tap(find.byKey(const Key('palette_auto')));
    await tester.pump();
    expect(container.read(appearanceProvider).palette, isNull);
  });

  for (final locale in MemoLocale.values) {
    for (final width in [340.0, 560.0, 1000.0]) {
      testWidgets('fits at ${width.toInt()} px in ${locale.name}, also with large text', (tester) async {
        final previous = L10n.locale;
        addTearDown(() => L10n.setLocale(previous));
        L10n.setLocale(locale);
        await pump(tester, size: Size(width, 2600), textScale: 1.3);
        expect(tester.takeException(), isNull);
      });
    }
  }
}
