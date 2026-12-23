// Renders the real app shell in every design into PNG files, so a change to the
// look can be judged by eye without a device:
//
//   flutter test tool/gallery --update-goldens
//
// The pictures land in tool/gallery/goldens (git-ignored). The "UI Gallery"
// workflow does the same and keeps them as a build artifact. This is not a
// comparison test: it lives outside test/ and is never part of the normal run.
import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/core/theme.dart';
import 'package:memo_flutter/models/chat.dart';
import 'package:memo_flutter/screens/app_shell.dart';
import 'package:memo_flutter/widgets/settings_dialog.dart';

import 'harness.dart';

const _data = <String, Object>{
  '/api/chats': [
    {'id': 'c1', 'title': 'İstanbul gezi planı', 'created_at': '2026-12-20 10:00', 'updated_at': '2026-12-23 14:03', 'msg_count': 6},
    {'id': 'c2', 'title': 'Vergi evraklarını özetle', 'created_at': '2026-12-20 10:00', 'updated_at': '2026-12-23 14:03', 'msg_count': 12},
    {'id': 'c3', 'title': 'Python betiği', 'created_at': '2026-12-20 10:00', 'updated_at': '2026-12-22 14:03', 'msg_count': 4},
    {'id': 'c4', 'title': 'Haftalık yemek listesi', 'created_at': '2026-12-20 10:00', 'updated_at': '2026-12-22 14:03', 'msg_count': 9},
    {'id': 'c5', 'title': 'Ev kirası sözleşmesi', 'created_at': '2026-12-20 10:00', 'updated_at': '2026-11-23 14:03', 'msg_count': 3},
  ],
};

const _messages = [
  ChatMessage(
    role: 'user',
    content: 'Hafta sonu için İstanbul planı yapar mısın?',
    timestamp: '14:02',
  ),
  ChatMessage(
    role: 'assistant',
    timestamp: '14:02',
    memoryUsed: 2,
    durationSecs: 3.1,
    content: '''
Cuma akşamı geleceğini söylemiştin, planı ona göre kaydırdım:

### Cumartesi
- **09.00** Topkapı Sarayı, bilet önceden
- **13.00** Karaköy'de öğle yemeği

```python
for gun in plan:
    print(gun.saat, gun.yer)
```

Takvimine de ekleyeyim mi?''',
  ),
  ChatMessage(
    role: 'user',
    content: 'Evet, ekle. Pazar da boş kalsın.',
    timestamp: '14:03',
  ),
];

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUpAll(loadGalleryFonts);

  // The brightness each design was drawn in first, then the other one.
  const drawn = {
    MemoDesign.classic: Brightness.dark,
    MemoDesign.page: Brightness.light,
    MemoDesign.soft: Brightness.light,
    MemoDesign.studio: Brightness.dark,
    MemoDesign.console: Brightness.dark,
  };
  const phone = Size(390, 844);
  for (final design in MemoDesign.values) {
    final appearance = Appearance(design: design);
    for (final brightness in Brightness.values) {
      testWidgets('${design.name} ${brightness.name}', (tester) async {
        await renderShell(
          tester,
          name: '${design.name}_${brightness.name}',
          appearance: appearance,
          brightness: brightness,
          data: _data,
          messages: _messages,
        );
      }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
    }
    testWidgets('${design.name} phone', (tester) async {
      await renderShell(
        tester,
        name: '${design.name}_phone',
        appearance: appearance,
        brightness: drawn[design]!,
        size: phone,
        data: _data,
        messages: _messages,
      );
    }, variant: TargetPlatformVariant.only(TargetPlatform.android));
  }

  // The other pages on a phone.
  for (final page in ['model_store', 'calendar_title', 'tab_mail', 'routines_title', 'tab_dev_gateway']) {
    testWidgets('phone page $page', (tester) async {
      Future<void> tap(Finder what) async {
        await tester.tap(what);
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 400));
      }

      await renderShell(
        tester,
        name: 'phone_$page',
        appearance: const Appearance(),
        brightness: Brightness.dark,
        size: phone,
        data: _data,
        messages: _messages,
        act: (_) async {
          await tap(find.byIcon(Icons.menu));
          await tap(find.text(L10n.t('mobile_nav_menu_tab')));
          await tap(find.descendant(of: find.byType(Drawer), matching: find.text(L10n.t(page))));
        },
      );
    }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
  }

  testWidgets('settings', (tester) async {
    await renderShell(
      tester,
      name: 'settings_appearance',
      appearance: const Appearance(),
      brightness: Brightness.dark,
      data: _data,
      messages: _messages,
      act: (_) async => unawaited(showDialog<void>(
        context: tester.element(find.byType(AppShell)),
        builder: (_) => const SettingsDialog(initialTab: SettingsDialog.appearanceTabIndex),
      )),
    );
  }, variant: TargetPlatformVariant.only(TargetPlatform.linux));
}
