import 'package:flutter/material.dart';
import 'package:flutter_html/flutter_html.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/widgets/mail_body.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  test(
    'mail HTML preserves CSS while removing active content and all image sources',
    () {
      final document = prepareMailHtml('''
<style>.mail {color: #ff0000; font-weight: bold}</style>
<div class="mail" onclick="alert(1)">Türkçe İğüşöç</div>
<img src="https://tracker.example/pixel" srcset="https://tracker.example/2" alt="Logo">
<script>attack()</script><iframe src="https://tracker.example"></iframe>
<link rel="stylesheet" href="https://tracker.example/a.css">
<a href="javascript:alert(1)">Bad link</a><a href="https://example.com">Good link</a>
''');
      expect(document.querySelector('style')!.text, contains('#ff0000'));
      expect(
        document.querySelector('.mail')!.attributes.containsKey('onclick'),
        isFalse,
      );
      expect(document.querySelectorAll('img,script,iframe,link'), isEmpty);
      expect(document.querySelectorAll('a').first.attributes['href'], isNull);
      expect(
        document.querySelectorAll('a').last.attributes['href'],
        'https://example.com',
      );
      expect(document.body!.text, contains('Logo'));
      expect(safeMailLink('file:///etc/passwd'), isNull);
      expect(safeMailLink('data:text/html,attack'), isNull);
      expect(safeMailLink('mailto:a@example.com'), isNotNull);
    },
  );

  test('remote images only with consent; inline images and bgcolor kept', () {
    const source = '''
<table><tr><td bgcolor="1a2b3c" style="color:#ffffff">Beyaz yazı</td>
<td bgcolor="red;background:url(x)">X</td></tr></table>
<img src="https://cdn.example/banner.png" width="600" height="200" alt="Banner" onerror="x()" srcset="https://t.example/2">
<img src="//cdn.example/logo.png" alt="Logo">
<img src="data:image/png;base64,iVBORw0KGgo=" alt="Inline">
<img src="cid:part1" alt="Cid">
<img src="javascript:alert(1)" alt="Bad">
''';
    final blocked = prepareMailHtmlDetailed(source);
    expect(blocked.hasRemoteImages, isTrue);
    final blockedImgs = blocked.document.querySelectorAll('img');
    expect(blockedImgs.map((e) => e.attributes['src']), [
      'data:image/png;base64,iVBORw0KGgo=',
    ]);
    expect(blocked.document.body!.text, contains('Banner'));
    final cells = blocked.document.querySelectorAll('td');
    expect(
      cells.first.attributes['style'],
      startsWith('background-color: #1a2b3c;'),
    );
    expect(cells.last.attributes['style'], isNull);

    final allowed = prepareMailHtmlDetailed(source, allowRemoteImages: true);
    final imgs = allowed.document.querySelectorAll('img');
    expect(imgs.map((e) => e.attributes['src']), [
      'https://cdn.example/banner.png',
      'https://cdn.example/logo.png',
      'data:image/png;base64,iVBORw0KGgo=',
    ]);
    expect(imgs.first.attributes.keys.toSet(), {
      'src',
      'alt',
      'width',
      'height',
    });
    expect(allowed.document.body!.text, contains('Cid'));
    expect(allowed.document.body!.text, contains('Bad'));
    expect(prepareMailHtmlDetailed('<p>x</p>').hasRemoteImages, isFalse);
  });

  test('legacy align/valign become CSS; table align stays an attribute', () {
    final doc = prepareMailHtml(
      '<table align="center"><tr><td align="center" valign="middle" '
      'style="color:red">x</td><td align="javascript:x" valign="baseline">y'
      '</td></tr></table>',
    );
    final cells = doc.querySelectorAll('td');
    expect(
      cells.first.attributes['style'],
      'text-align: center; vertical-align: middle; color:red',
    );
    expect(cells.last.attributes['style'], isNull);
    expect(doc.querySelector('table')!.attributes['align'], 'center');
    expect(doc.querySelector('table')!.attributes['style'], isNull);
    // Percentage sizes collapse flutter_html boxes to zero width.
    final sized = prepareMailHtml(
      '<style>.w{width:100%;color:#123456}</style>'
      '<div class="w" style="max-width:100%; width:100% ;height:50%;'
      'width:600px;color:red">x</div>',
    );
    expect(
      sized.querySelector('div')!.attributes['style']!.replaceAll(' ', ''),
      'width:600px;color:red',
    );
    expect(sized.querySelector('style')!.text, '.w{color:#123456}');
  });

  testWidgets('malformed inline image shows alt text instead of crashing', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({});
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(
            child: MailBody(
              textBody: '',
              htmlBody:
                  '<p>x</p><img src="data:image/png;base64,%%%not-base64" alt="Bozuk">',
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.byType(Image), findsNothing);
    expect(find.text('Bozuk'), findsOneWidget);
  });

  testWidgets('remote images load by default and can be blocked', (
    tester,
  ) async {
    L10n.setLocale(MemoLocale.tr);
    SharedPreferences.setMockInitialValues({});
    const html =
        '<p>Bülten</p><img src="https://cdn.example/a.png" width="600" height="200" alt="A">';
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: SizedBox(
            width: 320,
            child: SingleChildScrollView(
              child: MailBody(textBody: '', htmlBody: html),
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byType(Image), findsOneWidget);
    // Scaled to the 320px pane with the declared 3:1 ratio, no overflow.
    final size = tester.getSize(find.byType(AspectRatio));
    expect(size.width, lessThanOrEqualTo(320));
    expect(size.width / size.height, closeTo(3, 0.01));

    await tester.tap(find.text(L10n.t('mail_body_block_images')));
    await tester.pumpAndSettle();
    expect(find.byType(Image), findsNothing);
    expect(find.textContaining('A', findRichText: true), findsWidgets);
    final prefs = await SharedPreferences.getInstance();
    expect(prefs.getBool(mailBlockRemoteImagesPrefKey), isTrue);

    await tester.tap(find.textContaining(L10n.t('mail_body_show_images')));
    await tester.pumpAndSettle();
    expect(find.byType(Image), findsOneWidget);
    expect(prefs.getBool(mailBlockRemoteImagesPrefKey), isFalse);
    expect(tester.takeException(), isNull);
  });

  for (final lang in [MemoLocale.tr, MemoLocale.en]) {
    testWidgets('styled Turkish HTML, table and plain toggle ($lang)', (
      tester,
    ) async {
      L10n.setLocale(lang);
      SharedPreferences.setMockInitialValues({});
      final semantics = tester.ensureSemantics();

      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: SingleChildScrollView(
              child: MailBody(
                textBody: 'Düz gövde ığüşöç',
                htmlBody: '''
<style>@media only screen and (max-width: 600px) { .red {width: 100%} }</style>
<style>.red {color: #ff0000; font-weight: bold}</style>
<p class="red">Biçimli İğüşöç</p>
<table><tr><td>Fatura</td><td>125 TL</td></tr></table>
<img src="https://tracker.example/pixel">
''',
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byType(Html), findsOneWidget);
      expect(
        find.textContaining('Biçimli İğüşöç', findRichText: true),
        findsWidgets,
      );
      expect(find.textContaining('125 TL', findRichText: true), findsWidgets);
      expect(find.byType(Image), findsOneWidget);
      bool redBold = false;
      void visit(InlineSpan span) {
        if (span is TextSpan) {
          if ((span.text ?? '').contains('Biçimli') &&
              span.style?.color == const Color(0xffff0000) &&
              span.style?.fontWeight == FontWeight.bold)
            redBold = true;
          for (final child in span.children ?? <InlineSpan>[]) {
            visit(child);
          }
        }
      }

      for (final rich in tester.widgetList<RichText>(find.byType(RichText))) {
        visit(rich.text);
      }
      expect(
        redBold,
        isTrue,
        reason: 'Embedded CSS must affect actual rendered text',
      );
      await tester.tap(find.text(L10n.t('mail_body_plain')));
      await tester.pumpAndSettle();
      expect(find.byType(Html), findsNothing);
      expect(find.text('Düz gövde ığüşöç'), findsOneWidget);
      expect(find.text(L10n.t('mail_body_formatted')), findsOneWidget);
      await tester.tap(find.text(L10n.t('mail_body_formatted')));
      await tester.pumpAndSettle();
      expect(find.textContaining('125 TL', findRichText: true), findsWidgets);
      await tester.pumpWidget(
        const MaterialApp(
          home: MailBody(
            textBody: 'Next message',
            htmlBody: '<p>Another mail</p>',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Another mail', findRichText: true),
        findsWidgets,
      );
      expect(tester.takeException(), isNull);
      semantics.dispose();
    });
  }
  tearDown(() => L10n.setLocale(MemoLocale.en));
}
