class FavoriteFolder {
  const FavoriteFolder({
    required this.id,
    required this.name,
    this.createdAt = 0,
  });

  static const defaultId = 'default';
  static const defaultFolder = FavoriteFolder(
    id: defaultId,
    name: '默认收藏夹',
  );
  static const maxFolders = 100;
  static const maxNameRunes = 30;

  final String id;
  final String name;
  final int createdAt;

  bool get isDefault => id == defaultId;

  factory FavoriteFolder.fromJson(Map<String, dynamic> json) {
    final id = json['id'];
    final name = json['name'];
    if (id is! String ||
        id.isEmpty ||
        id == defaultId ||
        id.length > 80 ||
        name is! String) {
      throw const FormatException('收藏夹无效');
    }
    final String valid;
    try {
      valid = validateName(name);
    } on StateError {
      throw const FormatException('收藏夹无效');
    }
    return FavoriteFolder(
      id: id,
      name: valid,
      createdAt: json['createdAt'] is num
          ? (json['createdAt'] as num).toInt()
          : 0,
    );
  }

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'createdAt': createdAt,
  };

  static String validateName(String value) {
    final name = value.trim().replaceAll(RegExp(r'\s+'), ' ');
    if (name.isEmpty || name.runes.length > maxNameRunes) {
      throw StateError('收藏夹名称需为 1–$maxNameRunes 个字');
    }
    return name;
  }
}
