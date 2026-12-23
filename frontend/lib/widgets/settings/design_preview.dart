import 'package:flutter/material.dart';

import '../../core/theme.dart';

/// A small drawing of what an [Appearance] looks like: navigation, chat list,
/// a few messages and the composer, in its real colours, corners and message
/// layout. Purely decorative — the caller provides the name.
class DesignPreview extends StatelessWidget {
  const DesignPreview({
    super.key,
    required this.appearance,
    required this.brightness,
  });

  final Appearance appearance;
  final Brightness brightness;

  @override
  Widget build(BuildContext context) {
    return ExcludeSemantics(
      child: AspectRatio(
        aspectRatio: _PreviewPainter.size.width / _PreviewPainter.size.height,
        child: CustomPaint(
          painter: _PreviewPainter(
            appearance,
            brightness,
            MemoTheme.resolve(appearance, brightness),
          ),
        ),
      ),
    );
  }
}

class _PreviewPainter extends CustomPainter {
  _PreviewPainter(this.appearance, this.brightness, this.c);

  final Appearance appearance;
  final Brightness brightness;
  final ThemeColors c;

  /// Everything below is drawn in this coordinate system and scaled.
  static const size = Size(200, 124);

  DesignSpec get _design => appearance.design.spec;

  /// Panels are translucent in the frosted theme; on a flat drawing that would
  /// only look washed out.
  Color get _panel => c.bgPanel.withValues(alpha: 1);

  @override
  void paint(Canvas canvas, Size actual) {
    canvas.save();
    canvas.scale(actual.width / size.width, actual.height / size.height);
    canvas.drawRect(Offset.zero & size, Paint()..color = c.bgApp);

    final page = _design.messages == MessageLayout.page;
    final floating = c.floating;
    final rail = floating
        ? const Rect.fromLTWH(5, 5, 17, 114)
        : const Rect.fromLTWH(0, 0, 19, 124);
    final list = floating
        ? const Rect.fromLTWH(26, 5, 42, 114)
        : const Rect.fromLTWH(19, 0, 45, 124);
    for (final panel in [rail, list]) {
      if (page) continue;
      final shape = RRect.fromRectAndRadius(
        panel,
        Radius.circular(floating ? _design.radiusLg / 4 : 0),
      );
      canvas.drawRRect(shape, Paint()..color = _panel);
      canvas.drawRRect(shape, _stroke(c.borderSoft));
    }
    _drawRail(canvas, rail);
    _drawChatList(canvas, list);
    _drawChat(canvas, Rect.fromLTRB(list.right + 8, 8, size.width - 8, 118));
    canvas.restore();
  }

  Paint _stroke(Color color) => Paint()
    ..color = color
    ..style = PaintingStyle.stroke
    ..strokeWidth = 0.8;

  void _box(Canvas canvas, Rect rect, Color color, double radius) {
    canvas.drawRRect(
      RRect.fromRectAndRadius(rect, Radius.circular(radius)),
      Paint()..color = color,
    );
  }

  /// A line of text.
  void _line(Canvas canvas, double x, double y, double width, Color color) =>
      _box(canvas, Rect.fromLTWH(x, y, width, 2.6), color, 1.3);

  void _drawRail(Canvas canvas, Rect rail) {
    final filled = _design.messages == MessageLayout.messenger;
    final barred = !_design.shadows;
    final x = rail.center.dx;
    _box(
      canvas,
      Rect.fromCenter(center: Offset(x, rail.top + 11), width: 9, height: 9),
      c.accent,
      _design.radiusSm / 3.5,
    );
    for (var i = 0; i < 4; i++) {
      final center = Offset(x, rail.top + 28 + i * 14);
      final active = i == 0;
      if (active && barred) {
        canvas.drawRect(
          Rect.fromLTWH(rail.left, center.dy - 5, 1.4, 10),
          Paint()..color = c.accent,
        );
      } else if (active) {
        _box(
          canvas,
          Rect.fromCenter(center: center, width: 12, height: 12),
          filled ? c.accent : c.accent.withValues(alpha: 0.18),
          filled ? 6 : _design.radiusSm / 3,
        );
      }
      _box(
        canvas,
        Rect.fromCenter(center: center, width: 5, height: 5),
        !active ? c.textDim : (filled ? c.textInverse : c.accent),
        1.4,
      );
    }
  }

  void _drawChatList(Canvas canvas, Rect list) {
    final details = _design.sidebarDetails;
    final step = details ? 16.0 : 12.0;
    for (var i = 0; i < 5; i++) {
      final row = Rect.fromLTWH(
        list.left + (_design.shadows ? 3 : 0),
        list.top + 8 + i * step,
        list.width - (_design.shadows ? 6 : 0),
        step - 2,
      );
      final inverted = i == 0 && _design.messages == MessageLayout.console;
      if (i == 0) {
        _box(
          canvas,
          row,
          inverted ? c.accent : c.accent.withValues(alpha: 0.16),
          _design.radiusSm / 3.5,
        );
      }
      final width = const [24.0, 19.0, 26.0, 16.0, 22.0][i];
      final titleY = row.top + (details ? 3.4 : (row.height - 2.6) / 2);
      _line(
        canvas,
        row.left + 5,
        titleY,
        width,
        inverted ? c.textInverse : (i == 0 ? c.textMain : c.textMuted),
      );
      if (details) {
        _line(canvas, row.left + 5, titleY + 5, width * 0.6,
            c.textDim.withValues(alpha: 0.55));
      }
    }
  }

  void _drawChat(Canvas canvas, Rect area) {
    final ink = c.textMain.withValues(alpha: 0.82);
    final soft = _design.radiusMd / 3.2;
    final composerTop = area.bottom - 15;
    switch (_design.messages) {
      case MessageLayout.bubbles || MessageLayout.messenger:
        final messenger = _design.messages == MessageLayout.messenger;
        final own = messenger ? c.accent : c.accent.withValues(alpha: 0.18);
        final ownInk = messenger ? c.textInverse : ink;
        final first = Rect.fromLTWH(area.right - 54, area.top + 4, 54, 13);
        _box(canvas, first, own, soft);
        _line(canvas, first.left + 6, first.top + 5.2, 40, ownInk);
        final answer = Rect.fromLTWH(area.left + 12, area.top + 23, 82, 40);
        _box(
          canvas,
          Rect.fromLTWH(area.left, area.top + 23, 9, 9),
          c.accent.withValues(alpha: 0.22),
          messenger ? 4.5 : 2.6,
        );
        _box(canvas, answer, _panel, soft);
        if (!messenger) {
          canvas.drawRRect(
            RRect.fromRectAndRadius(answer, Radius.circular(soft)),
            _stroke(c.borderSoft),
          );
        }
        _paragraph(canvas, answer.left + 6, answer.top + 6, 68, ink);
        final last = Rect.fromLTWH(area.right - 38, area.top + 69, 38, 13);
        _box(canvas, last, own, soft);
        _line(canvas, last.left + 6, last.top + 5.2, 24, ownInk);
      case MessageLayout.page:
        final left = area.left + 12;
        final right = area.right - 12;
        _box(canvas, Rect.fromLTRB(right - 48, area.top + 4, right, area.top + 17),
            c.bgElement, soft);
        _line(canvas, right - 42, area.top + 9.2, 36, ink);
        _paragraph(canvas, left, area.top + 25, right - left, ink);
        _line(canvas, left, area.top + 62, 58, ink);
        _line(canvas, left, area.top + 68, 40, ink);
      case MessageLayout.rows:
        var y = area.top - 4;
        for (final own in [true, false, true]) {
          final height = own ? 19.0 : 42.0;
          final row = Rect.fromLTRB(area.left - 8, y, size.width, y + height);
          if (!own) canvas.drawRect(row, Paint()..color = _panel);
          canvas.drawLine(row.bottomLeft, row.bottomRight, _stroke(c.borderHover));
          _line(canvas, area.left, y + 4, 14, own ? c.textMuted : c.accent);
          if (own) {
            _line(canvas, area.left, y + 11, 52, ink);
          } else {
            _paragraph(canvas, area.left, y + 11, area.width - 6, ink);
          }
          y += height;
        }
      case MessageLayout.console:
        var y = area.top + 2;
        for (final own in [true, false, true]) {
          _box(canvas, Rect.fromLTWH(area.left, y - 0.4, 3.4, 3.4), c.accent,
              own ? 0 : 1.7);
          if (own) {
            _line(canvas, area.left + 8, y, 54, c.accent);
            y += 13;
          } else {
            _paragraph(canvas, area.left + 8, y, area.width - 14, ink);
            y += 36;
          }
        }
    }

    final card = c.floating || _design.messages == MessageLayout.page;
    final inset = _design.messages == MessageLayout.page ? 12.0 : 0.0;
    final composer = card
        ? Rect.fromLTRB(area.left + inset, composerTop, area.right - inset, area.bottom)
        : Rect.fromLTRB(area.left, composerTop + 1, area.right - 15, area.bottom);
    if (!card) {
      canvas.drawLine(
        Offset(area.left - 8, composerTop - 4),
        Offset(size.width, composerTop - 4),
        _stroke(c.borderHover),
      );
    }
    if (_design.messages == MessageLayout.console) {
      _box(canvas, Rect.fromLTWH(area.left, composerTop + 6, 3.4, 3.4), c.accent, 0);
    } else {
      final shape = RRect.fromRectAndRadius(
        composer,
        Radius.circular(card ? _design.radiusLg / 3.4 : _design.radiusMd / 3.2),
      );
      canvas.drawRRect(shape, Paint()..color = _panel);
      canvas.drawRRect(shape, _stroke(c.borderHover));
    }
    _line(canvas, area.left + inset + 9, composerTop + 6.4, 34,
        c.textDim.withValues(alpha: 0.7));
    _box(
      canvas,
      Rect.fromLTWH(area.right - inset - 12, composerTop + 2.5, 10, 10),
      c.accent,
      card ? 5 : _design.radiusSm / 3.2,
    );
  }

  void _paragraph(Canvas canvas, double x, double y, double width, Color ink) {
    _line(canvas, x, y, width, ink);
    _line(canvas, x, y + 6, width * 0.86, ink);
    _box(
      canvas,
      Rect.fromLTWH(x, y + 12.5, width * 0.9, 9),
      c.bgElement.withValues(alpha: 1),
      _design.radiusSm / 4,
    );
    _line(canvas, x + 4, y + 15.7, width * 0.42, c.textMuted);
    _line(canvas, x, y + 25.5, width * 0.6, ink);
  }

  @override
  bool shouldRepaint(_PreviewPainter old) =>
      old.appearance != appearance || old.brightness != brightness;
}
