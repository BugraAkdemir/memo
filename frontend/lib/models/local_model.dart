/// Local model on disk — mirrors Go `modelstore.LocalModel`
class LocalModel {
  final String repoId;
  final String filename;
  final int size;
  final String path;
  final bool isEmbedding;
  final bool isVision;
  /// Whether this model supports tool/function calling — confirmed either
  /// by HF's own tags (download time) or, more reliably, by the model's
  /// own embedded GGUF chat template actually referencing tool_calls
  /// (internal/gguf.Metadata.SupportsTools) — a real signal read from the
  /// file itself, not a guess based on the model's name or family.
  final bool supportsTools;
  final bool supportsVision;
  final bool supportsCode;
  final List<String> tags;
  /// This model's own trained context length, read backend-side from its
  /// GGUF header (0 = unknown — an architecture the backend parser doesn't
  /// recognize). Used to bound the context-size control in
  /// ModelConfigDialog so the user can't request more than the model can
  /// actually support (that used to crash llama-server outright).
  final int maxContext;

  /// The context size the person chose for this model, 0 when Memo picks one.
  final int ctxSize;

  /// How many files of a model in several parts are not on disk; it cannot start
  /// then.
  final int missingParts;

  const LocalModel({
    required this.repoId,
    required this.filename,
    required this.size,
    required this.path,
    required this.isEmbedding,
    this.isVision = false,
    this.supportsTools = false,
    this.supportsVision = false,
    this.supportsCode = false,
    this.tags = const [],
    this.maxContext = 0,
    this.ctxSize = 0,
    this.missingParts = 0,
  });

  factory LocalModel.fromJson(Map<String, dynamic> json) => LocalModel(
        repoId: json['repo_id'] as String? ?? '',
        filename: json['filename'] as String? ?? '',
        size: json['size'] as int? ?? 0,
        path: json['path'] as String? ?? '',
        isEmbedding: json['is_embedding'] as bool? ?? false,
        isVision: (json['mmproj_path'] as String?)?.isNotEmpty ?? false,
        supportsTools: json['supports_tools'] as bool? ?? false,
        supportsVision: json['supports_vision'] as bool? ?? false,
        supportsCode: json['supports_code'] as bool? ?? false,
        tags: (json['tags'] as List<dynamic>?)?.map((e) => e.toString()).toList() ?? [],
        maxContext: json['max_context'] as int? ?? 0,
        ctxSize: json['ctx_size'] as int? ?? 0,
        missingParts: json['missing_parts'] as int? ?? 0,
      );

  /// Human-readable file size
  String get sizeFormatted {
    if (size >= 1024 * 1024 * 1024) {
      return '${(size / (1024 * 1024 * 1024)).toStringAsFixed(1)} GB';
    } else if (size >= 1024 * 1024) {
      return '${(size / (1024 * 1024)).toStringAsFixed(1)} MB';
    } else {
      return '${(size / 1024).toStringAsFixed(0)} KB';
    }
  }
}

/// Hugging Face search result — mirrors Go `modelstore.HFModelResult`
class HFModelResult {
  final String id;
  final String author;
  final int downloads;
  final int likes;
  final List<String> tags;
  final String lastModified;

  const HFModelResult({
    required this.id,
    required this.author,
    required this.downloads,
    required this.likes,
    required this.tags,
    this.lastModified = '',
  });

  factory HFModelResult.fromJson(Map<String, dynamic> json) => HFModelResult(
        id: json['id'] as String? ?? '',
        author: json['author'] as String? ?? '',
        downloads: json['downloads'] as int? ?? 0,
        likes: json['likes'] as int? ?? 0,
        tags: (json['tags'] as List<dynamic>?)
                ?.map((e) => e.toString())
                .toList() ??
            [],
        lastModified: json['lastModified'] as String? ?? '',
      );

  static const _toolTags = {'function-calling', 'tool-use', 'tool-calling', 'tools'};
  static const _visionTags = {
    'image-to-text', 'visual-question-answering', 'image-text-to-text', 'vision', 'multimodal',
  };
  static const _codeTags = {'code', 'code-generation', 'coding'};

  bool get supportsTools => tags.any((t) => _toolTags.contains(t.toLowerCase()));
  bool get supportsVision => tags.any((t) => _visionTags.contains(t.toLowerCase()));
  bool get supportsCode => tags.any((t) => _codeTags.contains(t.toLowerCase()));
}

/// GGUF file within a HF repo — mirrors Go `modelstore.GGUFFile`
class GGUFFile {
  /// The first file when the model comes in several.
  final String filename;

  /// All files together.
  final int size;

  /// Number of files, 1 for an ordinary model.
  final int parts;

  const GGUFFile({required this.filename, required this.size, this.parts = 1});

  factory GGUFFile.fromJson(Map<String, dynamic> json) => GGUFFile(
        filename: json['filename'] as String? ?? '',
        size: json['size'] as int? ?? 0,
        parts: json['parts'] as int? ?? 1,
      );

  /// The vision add-on of a model. It is downloaded together with the model and
  /// is no choice of its own.
  bool get isProjector {
    final name = filename.toLowerCase().split('/').last;
    return name.contains('mmproj') || name.contains('multimodal');
  }

  String get sizeFormatted {
    if (size >= 1024 * 1024 * 1024) {
      return '${(size / (1024 * 1024 * 1024)).toStringAsFixed(1)} GB';
    } else if (size >= 1024 * 1024) {
      return '${(size / (1024 * 1024)).toStringAsFixed(1)} MB';
    }
    return '${(size / 1024).toStringAsFixed(0)} KB';
  }
}

/// Download progress — mirrors Go `modelstore.DownloadProgress`
class DownloadProgress {
  final bool active;
  final String repoId;
  final String filename;
  final int totalBytes;
  final int downloaded;
  final double percent;
  final String speed;

  /// Why it stopped, a sentence in the interface language. [active] stays true.
  final String? error;

  /// A file of the server's own disk that is being copied, not a download.
  final bool isImport;

  /// Data is arriving, or about to.
  bool get running => active && !failed;
  bool get failed => error != null && error!.isNotEmpty;

  /// A model to chat with: not the small model behind the memory (the words the
  /// backend's isEmbeddingModel goes by) and not a model's picture component.
  bool get isChatModel {
    final name = '$filename $repoId'.toLowerCase();
    return !filename.toLowerCase().contains('mmproj') &&
        !const ['embed', 'nomic', 'bge', 'e5-', 'gte-'].any(name.contains);
  }

  const DownloadProgress({
    this.active = false,
    this.repoId = '',
    this.filename = '',
    this.totalBytes = 0,
    this.downloaded = 0,
    this.percent = 0,
    this.speed = '',
    this.error,
    this.isImport = false,
  });

  factory DownloadProgress.fromJson(Map<String, dynamic> json) =>
      DownloadProgress(
        active: json['active'] as bool? ?? false,
        repoId: json['repo_id'] as String? ?? '',
        filename: json['filename'] as String? ?? '',
        totalBytes: json['total_bytes'] as int? ?? 0,
        downloaded: json['downloaded'] as int? ?? 0,
        percent: (json['percent'] as num?)?.toDouble() ?? 0,
        speed: json['speed'] as String? ?? '',
        error: json['error'] as String?,
        isImport: json['kind'] == 'import',
      );
}
