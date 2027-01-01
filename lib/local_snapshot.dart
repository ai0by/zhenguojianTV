import 'dart:convert';

import 'package:shared_preferences/shared_preferences.dart';

class LocalSnapshot {
  LocalSnapshot(this.preferences) {
    reloadValues();
  }
  LocalSnapshot.empty(this.preferences);

  static const storageKey = 'localSnapshot.v1';
  static const libraryKeys = {
    'history',
    'favorites',
    // 0.10.5：独立追剧名单（与收藏完全拆开），存 Drama 列表 JSON。
    'followDramas',
    'favoriteFolders',
    'favoriteFolderAssignments',
    'followStates',
    'mediaHistory',
    'source',
    'multiSources',
    'hideVip',
    // 0.8.15 第二批：「黑洞」站源作用域（每个用户各自一份）。
    // 0.9.0 起 `sourceScope`（'normal'/'blackhole' 字符串）+ `scopeUnlocked`
    // （布尔）取代旧的 `blackhole` 布尔；旧键保留在名单里只为兼容老存档读取。
    'sourceScope',
    'scopeUnlocked',
    // 0.9.3：关于页彩蛋解锁位（长按作者 3 秒），决定站源弹窗是否出现
    // 「切换到黑洞站源」入口；与 `scopeUnlocked`（输过口令）分开存。
    'eggUnlocked',
    'blackhole',
    'playback',
    'precache',
    'downloadPreferences',
    'catalogView',
    'recentSearches',
    'recentSearches.normal',
    'recentSearches.blackhole',
    'phoneHomeV8',
    // 0.9.5：搜索方式（'remote' 远程优先 / 'local' 仅本地缓存）。
    'searchMode',
    // 站源管理中逐源「是否展示」开关（JSON 数组，存不展示的站源 id）。
    'hiddenSources',
    // 0.8.38：发现页顶部「分类分栏」要展示哪些分类（JSON 数组）。
    'discoverSections',
    'lanRecords',
    'lanSettings',
    'lanReceipts',
  };
  static const globalKeys = {
    'profiles',
    'activeProfile',
    'displayMode',
    'themeMode',
    'autoExport',
    'exportPosters',
    'autoUpdateCatalog',
    'autoPlayOnMobile',
  };
  final SharedPreferences preferences;
  Map<String, Object> _values = {};

  /// 每个用户各自一份的键（0.9.3：正则提到静态，`owns` 以前每次调用都新建）。
  static final _profileKey = RegExp(
    r'^profile\.[a-zA-Z0-9_-]{1,64}\.(history|favorites|followDramas|favoriteFolders|favoriteFolderAssignments|followStates|mediaHistory|source|multiSources|hiddenSources|hideVip|sourceScope|scopeUnlocked|eggUnlocked|blackhole|playback|precache|downloadPreferences|catalogView|recentSearches(\.(normal|blackhole))?|phoneHomeV8|searchMode|discoverSections|lanRecords|lanSettings|lanReceipts)$',
  );
  static const _booleanKeys = {
    'hideVip',
    // 0.9.0：`scopeUnlocked` 是布尔；`sourceScope` 是字符串，走 else 分支。
    'scopeUnlocked',
    // 0.9.3：彩蛋解锁位也是布尔。
    'eggUnlocked',
    // 0.8.15 第二批的旧键：老存档里是布尔，读进来还要能过校验，
    // 否则升级后直接抛「本地配置字段无效」把老用户锁在门外。
    'blackhole',
    'autoExport',
    'exportPosters',
    'autoUpdateCatalog',
    'autoPlayOnMobile',
  };

  static bool owns(String key) =>
      globalKeys.contains(key) ||
      libraryKeys.contains(key) ||
      _profileKey.hasMatch(key);

  Map<String, Object> get values => Map.of(_values);
  String? getString(String key) => _values[key] as String?;
  bool? getBool(String key) => _values[key] as bool?;

  void reloadValues() {
    final raw = preferences.getString(storageKey);
    if (raw == null) {
      _values = {
        for (final key in preferences.getKeys().where(owns))
          key: preferences.get(key)!,
      };
      _validate(_values);
      return;
    }
    final decoded = jsonDecode(raw) as Map;
    if (decoded['version'] != 1 || decoded['values'] is! Map) {
      throw const FormatException('本地配置快照无效');
    }
    final values = Map<String, Object>.from(decoded['values'] as Map);
    if (!values.containsKey('profiles')) {
      throw const FormatException('本地配置快照无效');
    }
    _validate(values);
    _values = values;
  }

  void _validate(Map<String, Object> values) {
    for (final entry in values.entries) {
      final bare = entry.key.startsWith('profile.')
          ? entry.key.split('.').skip(2).join('.')
          : entry.key;
      final boolean = _booleanKeys.contains(bare);
      if (!owns(entry.key) ||
          (boolean ? entry.value is! bool : entry.value is! String)) {
        throw const FormatException('本地配置字段无效');
      }
    }
  }

  Future<bool> _restore(Object? value) => switch (value) {
    null => preferences.remove(storageKey),
    String value => preferences.setString(storageKey, value),
    bool value => preferences.setBool(storageKey, value),
    int value => preferences.setInt(storageKey, value),
    double value => preferences.setDouble(storageKey, value),
    List<String> value => preferences.setStringList(storageKey, value),
    _ => Future.value(false),
  };

  Future<void> commit(Map<String, Object> values) async {
    if (values.keys.any((key) => !owns(key))) throw StateError('无效的本地配置字段');
    final content = jsonEncode({'version': 1, 'values': values});
    // 0.9.3：原来每次提交都额外 `utf8.encode(content)` 一整份只为量长度 ——
    // 播放时每 5 秒保存一次进度，就等于每 5 秒把整库快照多编码一遍。
    // UTF-8 每个 UTF-16 码元最多 3 字节，`length * 3` 没超上限就一定没超；
    // 只有接近上限（> 5.3M 字符）时才真去编码量字节数。
    const limit = 16 * 1024 * 1024;
    if (content.length > limit ~/ 3 && utf8.encode(content).length > limit) {
      throw StateError('本地记录超过保存上限，请先导出备份并清理记录');
    }
    final previous = preferences.get(storageKey);
    try {
      if (!await preferences.setString(storageKey, content)) {
        throw StateError('本地配置未能保存');
      }
    } catch (_) {
      try {
        await preferences.reload();
        if (preferences.get(storageKey) != previous) {
          final restored = await _restore(previous);
          if (!restored) throw StateError('无法恢复原配置');
          await preferences.reload();
          if (preferences.get(storageKey) != previous) {
            throw StateError('无法恢复原配置');
          }
        }
      } catch (_) {
        throw const SnapshotRecoveryRequired();
      }
      throw StateError('未能保存，原有记录已保留；请检查存储空间和权限后重试');
    }
    _values = Map.of(values);
  }
}

class SnapshotRecoveryRequired implements Exception {
  const SnapshotRecoveryRequired();
  @override
  String toString() => '无法确认本地配置保存结果，已锁定访问；请重新读取配置或恢复备份';
}
