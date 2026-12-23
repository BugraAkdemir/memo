/// Trouble with the person's own data that the backend reports until it is solved
/// or read — mirrors Go `webserver.Notice`.
class DataNotice {
  final String id;
  final String kind;
  final String path;
  final int count;
  final String detail;

  /// The connected agents a `mcp_general_memory` notice is about.
  final List<String> names;

  const DataNotice({
    required this.id,
    required this.kind,
    this.path = '',
    this.count = 0,
    this.detail = '',
    this.names = const [],
  });

  factory DataNotice.fromJson(Map<String, dynamic> json) => DataNotice(
        id: json['id'] is String ? json['id'] as String : '',
        kind: json['kind'] is String ? json['kind'] as String : '',
        path: json['path'] is String ? json['path'] as String : '',
        count: json['count'] is num ? (json['count'] as num).toInt() : 0,
        detail: json['detail'] is String ? json['detail'] as String : '',
        names: [
          if (json['names'] is List)
            for (final n in json['names'] as List)
              if (n is String) n,
        ],
      );
}
