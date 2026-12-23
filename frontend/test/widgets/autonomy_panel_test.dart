import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/widgets/autonomy_panel.dart';

void main() {
  // One click used to let mail leave in the person's name, with a text that
  // spoke of "candidates".
  testWidgets('automatic replies are switched on only after a clear yes', (tester) async {
    L10n.setLocale(MemoLocale.en);
    tester.view.physicalSize = const Size(480, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Map<String, dynamic>? saved;
    Widget panel(String mode) => MaterialApp(
          home: Scaffold(
            body: AutonomyPanel(
              settings: {'enabled': true, 'mail': true, 'mode': mode, 'grace_seconds': 120},
              actions: const [],
              busy: false,
              decisionReady: false,
              onOpenDecisionModel: () {},
              onSettings: (v) => saved = v,
              onCancel: (_) {},
            ),
          ),
        );
    await tester.pumpWidget(panel('draft_only'));
    final option = find.text(L10n.t('auto_full_auto'));
    await tester.ensureVisible(option);
    await tester.pumpAndSettle();
    expect(find.textContaining('120 seconds'), findsOneWidget);
    await tester.tap(option);
    await tester.pumpAndSettle();
    expect(find.text(L10n.t('auto_confirm_everyone', {'n': '120'})), findsOneWidget);
    expect(find.text(L10n.t('auto_needs_decision')), findsOneWidget);
    await tester.tap(find.descendant(of: find.byType(AlertDialog), matching: find.text(L10n.t('cancel'))));
    await tester.pumpAndSettle();
    expect(saved, isNull);

    await tester.tap(option);
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('auto_confirm_yes')));
    await tester.pumpAndSettle();
    expect(saved?['mode'], 'full_auto');

    // On, but without the model it needs: said in the panel, with the way there.
    await tester.pumpWidget(panel('full_auto'));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const ValueKey('auto-open-decision')));
    expect(find.text(L10n.t('auto_needs_decision')), findsOneWidget);
  });

  for (final locale in MemoLocale.values) {
    testWidgets('autonomy settings and cancellation are reviewable ($locale)', (
      tester,
    ) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      tester.view.physicalSize = const Size(480, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      Map<String, dynamic>? saved;
      String? cancelled;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: AutonomyPanel(
              settings: const {
                'enabled': false,
                'mode': 'draft_only',
                'grace_seconds': 60,
              },
              actions: const [
                {
                  'id': 'a',
                  'recipient': 'friend@example.com',
                  'channel': 'mail',
                  'body': 'Review draft',
                  'state': 'pending',
                  'reason': 'drafted',
                  'conflict': true,
                  'draft_saved': true,
                },
                {
                  'id': 'failed',
                  'recipient': 'friend@example.com',
                  'channel': 'mail',
                  'state': 'failed',
                  'reason': 'reply_timeout',
                },
              ],
              auditLog: const [
                {
                  'id': 1,
                  'action': 'draft_queued',
                  'contact_id': 'c-1',
                  'at': '2026-11-03T12:00:00Z',
                },
              ],
              busy: false,
              onSettings: (v) => saved = v,
              onCancel: (v) => cancelled = v,
            ),
          ),
        ),
      );
      await tester.tap(find.byType(Switch).first);
      await tester.pump();
      expect(saved?['enabled'], isTrue);
      expect(saved?['mode'], 'draft_only');
      await tester.ensureVisible(find.text(L10n.t('auto_manual')));
      await tester.pumpAndSettle();
      await tester.tap(find.text(L10n.t('auto_manual')).hitTestable());
      await tester.pumpAndSettle();
      expect(saved?['mode'], 'manual');
      await tester.scrollUntilVisible(
        find.text('Review draft'),
        300,
        scrollable: find.byType(Scrollable).first,
      );
      expect(find.text(L10n.t('auto_conflict')), findsOneWidget);
      expect(find.text(L10n.t('auto_saved')), findsOneWidget);
      await tester.scrollUntilVisible(
        find.text(L10n.t('cancel')).hitTestable(),
        150,
        scrollable: find
            .descendant(
              of: find.byType(AutonomyPanel),
              matching: find.byType(Scrollable),
            )
            .first,
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text(L10n.t('cancel')));
      expect(cancelled, 'a');
      await tester.scrollUntilVisible(
        find.text(L10n.t('auto_reason_timeout')),
        150,
        scrollable: find
            .descendant(
              of: find.byType(AutonomyPanel),
              matching: find.byType(Scrollable),
            )
            .first,
      );
      expect(find.text(L10n.t('auto_reason_timeout')), findsOneWidget);
      expect(find.text(L10n.t('auto_reason_review')), findsNothing);
      await tester.scrollUntilVisible(
        find.text(L10n.t('twin_audit_log_title')),
        150,
        scrollable: find
            .descendant(
              of: find.byType(AutonomyPanel),
              matching: find.byType(Scrollable),
            )
            .first,
      );
      await tester.tap(find.text(L10n.t('twin_audit_log_title')));
      await tester.pumpAndSettle();
      expect(find.text('draft_queued'), findsOneWidget);
      expect(tester.takeException(), isNull);
    });
  }
}
