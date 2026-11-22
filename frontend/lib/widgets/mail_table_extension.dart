// Table support for mail HTML rendered with flutter_html.
//
// Structure classes and `prepare` are adapted from flutter_html_table 3.0.0
// (MIT License, Copyright (c) 2019-2025 The flutter_html developers). The
// layout is rewritten: flutter_html_table sizes every table with a
// LayoutBuilder + intrinsic LayoutGrid, which throws "RenderBox.size accessed
// in _RenderLayoutBuilder.computeDryLayout" for the nested layout tables every
// marketing newsletter uses, then floods the log with "was not laid out"
// errors and leaves the mail blank. Here a table is a Column of Rows whose
// cells are Expanded by their declared width; nothing asks for intrinsic or
// dry sizes, so arbitrarily nested tables lay out in a single pass.

import 'package:flutter/material.dart';
import 'package:flutter_html/flutter_html.dart';

class MailTableExtension extends HtmlExtension {
  const MailTableExtension();

  @override
  Set<String> get supportedTags => const {
    'table',
    'tr',
    'tbody',
    'tfoot',
    'thead',
    'th',
    'td',
    'col',
    'colgroup',
  };

  @override
  StyledElement prepare(
    ExtensionContext context,
    List<StyledElement> children,
  ) {
    final name = context.elementName;
    final id = context.id;
    final classes = context.classes.toList();
    final node = context.node;
    if (name == 'table') {
      return MailTableElement(
        name: name,
        elementId: id,
        elementClasses: classes,
        tableStructure: children,
        cellDescendants: _cellDescendants(children),
        style: Style(display: Display.block),
        node: node,
      );
    }
    if (name == 'th' || name == 'td') {
      return MailTableCellElement(
        name: name,
        elementId: id,
        elementClasses: classes,
        children: children,
        style: name == 'th'
            ? Style(fontWeight: FontWeight.bold, display: Display.block)
            : Style(display: Display.block),
        node: node,
      );
    }
    if (name == 'tr') {
      return MailTableRowElement(
        name: name,
        elementId: id,
        elementClasses: classes,
        children: children,
        style: Style(display: Display.block),
        node: node,
      );
    }
    final isSection = name == 'tbody' || name == 'thead' || name == 'tfoot';
    // col / colgroup carry no content; widths come from the cells.
    return MailTableSectionElement(
      name: name,
      elementId: id,
      elementClasses: classes,
      children: isSection ? children : const [],
      style: Style(display: isSection ? Display.block : Display.none),
      node: node,
    );
  }

  @override
  InlineSpan build(ExtensionContext context) {
    if (context.elementName == 'table') {
      return WidgetSpan(
        child: CssBoxWidget(
          style: _boxOnly(context.style!),
          child: _MailTable(
            table: context.styledElement as MailTableElement,
            cells: context.builtChildrenMap!,
            direction: Directionality.of(context.buildContext!),
          ),
        ),
      );
    }
    // Rows / cells are laid out by their table; anything reaching here is a
    // stray cell outside a table and renders as plain block content.
    return WidgetSpan(
      child: CssBoxWidget.withInlineSpanChildren(
        children: context.inlineSpanChildren!,
        style: Style(),
        childIsReplaced: true,
      ),
    );
  }
}

/// Decoration-only copy of a table/cell style. Width and height are left out
/// on purpose: the table layout sizes cells itself, and flutter_html's CSS box
/// mis-sizes declared widths inside table cells.
Style _boxOnly(Style style) => Style(
  backgroundColor: style.backgroundColor,
  border: style.border,
  padding: style.padding,
  margin: style.margin,
  display: Display.block,
);

List<MailTableCellElement> _cellDescendants(List<StyledElement> children) {
  final out = <MailTableCellElement>[];
  for (final child in children) {
    if (child is MailTableCellElement) {
      out.add(child); // a nested table inside the cell owns its own cells
    } else if (child is! MailTableElement) {
      out.addAll(_cellDescendants(child.children));
    }
  }
  return out;
}

List<MailTableRowElement> _rows(List<StyledElement> structure) {
  final rows = <MailTableRowElement>[];
  for (final child in structure) {
    if (child is MailTableRowElement) {
      rows.add(child);
    } else if (child is MailTableSectionElement) {
      rows.addAll(_rows(child.children));
    }
  }
  return rows;
}

/// Parses an HTML length attribute: "600" / "600px" → px, "50%" → percent.
({double? px, double? percent}) parseHtmlLength(String? raw) {
  final value = (raw ?? '').trim().toLowerCase();
  if (value.isEmpty) return (px: null, percent: null);
  if (value.endsWith('%')) {
    final p = double.tryParse(value.substring(0, value.length - 1));
    return (px: null, percent: p != null && p > 0 ? p : null);
  }
  final px = double.tryParse(value.replaceAll('px', ''));
  return (px: px != null && px > 0 ? px : null, percent: null);
}

class _MailTable extends StatelessWidget {
  const _MailTable({
    required this.table,
    required this.cells,
    required this.direction,
  });

  final MailTableElement table;
  final Map<StyledElement, InlineSpan> cells;
  final TextDirection direction;

  @override
  Widget build(BuildContext context) {
    final rows = _rows(table.tableStructure);
    if (rows.isEmpty) return const SizedBox.shrink();
    final attrs = table.attributes;
    final cssWidth = table.style.width;
    final width = parseHtmlLength(
      attrs['width'] ??
          (cssWidth != null && cssWidth.unit == Unit.px
              ? '${cssWidth.value}'
              : null),
    );
    final padding = (double.tryParse(attrs['cellpadding'] ?? '') ?? 0).clamp(
      0.0,
      32.0,
    );
    final spacing = (double.tryParse(attrs['cellspacing'] ?? '') ?? 0).clamp(
      0.0,
      16.0,
    );

    Widget body = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        for (var r = 0; r < rows.length; r++) ...[
          if (r > 0 && spacing > 0) SizedBox(height: spacing),
          _row(rows[r], width.px, padding, spacing),
        ],
      ],
    );
    if (width.px != null) {
      body = ConstrainedBox(
        constraints: BoxConstraints(maxWidth: width.px!),
        child: body,
      );
    } else if (width.percent != null && width.percent! < 100) {
      body = FractionallySizedBox(
        widthFactor: (width.percent! / 100).clamp(0.05, 1.0),
        child: body,
      );
    }
    final align = (attrs['align'] ?? '').toLowerCase();
    return Align(
      alignment: switch (align) {
        'center' => Alignment.topCenter,
        'right' => AlignmentDirectional.topEnd.resolve(direction),
        // A fixed-width table inside a centred cell (the classic 600px
        // newsletter container) follows the inherited text alignment.
        _ => switch (table.style.textAlign) {
          TextAlign.center => Alignment.topCenter,
          TextAlign.right => Alignment.topRight,
          _ => AlignmentDirectional.topStart.resolve(direction),
        },
      },
      heightFactor: 1,
      child: body,
    );
  }

  Widget _row(
    MailTableRowElement row,
    double? tablePx,
    double padding,
    double spacing,
  ) {
    final rowCells = row.children.whereType<MailTableCellElement>().toList();
    if (rowCells.isEmpty) return const SizedBox.shrink();
    final weights = _weights(rowCells, tablePx);
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      textDirection: direction,
      children: [
        for (var i = 0; i < rowCells.length; i++) ...[
          if (i > 0 && spacing > 0) SizedBox(width: spacing),
          Expanded(
            flex: (weights[i] * 100).round().clamp(1, 1 << 20),
            child: _cell(rowCells[i], row, padding),
          ),
        ],
      ],
    );
  }

  List<double> _weights(List<MailTableCellElement> rowCells, double? tablePx) {
    final basis = tablePx ?? 600;
    final declared = <double?>[
      for (final cell in rowCells)
        () {
          final length = parseHtmlLength(
            cell.attributes['width'] ?? _cssWidth(cell),
          );
          if (length.percent != null) return length.percent!;
          if (length.px != null) return length.px! / basis * 100;
          return null;
        }(),
    ];
    final knownSum = declared.whereType<double>().fold<double>(
      0,
      (a, b) => a + b,
    );
    final unknown = declared.where((d) => d == null).length;
    final minFill = 100 / (rowCells.length * 4);
    final fill = unknown == 0
        ? 0.0
        : ((100 - knownSum) / unknown).clamp(minFill, 100.0);
    return [
      for (var i = 0; i < rowCells.length; i++)
        (declared[i] ?? fill * rowCells[i].colspan).clamp(0.5, 10000.0),
    ];
  }

  String? _cssWidth(MailTableCellElement cell) {
    final width = cell.style.width;
    if (width == null) return null;
    return switch (width.unit) {
      Unit.percent => '${width.value}%',
      Unit.px => '${width.value}',
      _ => null,
    };
  }

  Widget _cell(
    MailTableCellElement cell,
    MailTableRowElement row,
    double padding,
  ) {
    final style = cell.style.merge(row.style);
    Widget content = CssBoxWidget.withInlineSpanChildren(
      children: [cells[cell] ?? const TextSpan(text: '')],
      style: Style(),
    );
    if (padding > 0 && style.padding == null) {
      content = Padding(padding: EdgeInsets.all(padding), child: content);
    }
    return CssBoxWidget(
      style: _boxOnly(style),
      child: Align(
        alignment: _cellAlignment(style),
        heightFactor: 1,
        child: content,
      ),
    );
  }

  Alignment _cellAlignment(Style style) {
    final vertical = switch (style.verticalAlign) {
      VerticalAlign.middle => 0.0,
      VerticalAlign.bottom => 1.0,
      _ => -1.0,
    };
    final rtl = direction == TextDirection.rtl;
    final horizontal = switch (style.textAlign) {
      TextAlign.center => 0.0,
      TextAlign.right => 1.0,
      TextAlign.left => -1.0,
      TextAlign.end => rtl ? -1.0 : 1.0,
      _ => rtl ? 1.0 : -1.0,
    };
    return Alignment(horizontal, vertical);
  }
}

class MailTableCellElement extends StyledElement {
  MailTableCellElement({
    required super.name,
    required super.elementId,
    required super.elementClasses,
    required super.children,
    required super.style,
    required super.node,
  }) : colspan = (int.tryParse(node.attributes['colspan'] ?? '1') ?? 1).clamp(
         1,
         50,
       );

  final int colspan;
}

class MailTableElement extends StyledElement {
  MailTableElement({
    required super.name,
    required super.elementId,
    required super.elementClasses,
    required List<MailTableCellElement> cellDescendants,
    required this.tableStructure,
    required super.style,
    required super.node,
  }) : super(children: cellDescendants);

  final List<StyledElement> tableStructure;
}

class MailTableSectionElement extends StyledElement {
  MailTableSectionElement({
    required super.name,
    required super.elementId,
    required super.elementClasses,
    required super.children,
    required super.style,
    required super.node,
  });
}

class MailTableRowElement extends StyledElement {
  MailTableRowElement({
    required super.name,
    required super.elementId,
    required super.elementClasses,
    required super.children,
    required super.style,
    required super.node,
  });
}
