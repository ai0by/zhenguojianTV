import 'dart:convert';

import 'app_build.dart';

class SourceSite {
  const SourceSite(this.id, this.name, this.description);
  final String id;
  final String name;
  final String description;
  bool get onlineSearch =>
      id == 'hongguo' ||
      id == 'huangju' ||
      id == '51duanju' ||
      id == 'yeguo' ||
      id == 'xiangjiao' ||
      id == 'ezdmw' ||
      // 青空次元（0.8.15）：搜索走同一个 JSON 目录接口，支持翻页。
      id == 'sorani' ||
      // 河马剧场（0.8.17）：搜索走 /seo/video/6007，index 就是页码。
      id == 'hema' ||
      // 禁果（2026-12）：搜索走 /dramas?sort=latest&q=，与目录同一套 JSON。
      id == 'jinguo' ||
      // 2048AI（2026-12）：成人向 AI 短剧，搜索走 /search?contentType=all。
      id == '2048ai' ||
      // 91短剧 / 热浪短剧（2026-12）：成人向，搜索走 /api/search/result。
      id == '91dj' ||
      id == 'relang' ||
      // 森林资源（2026-12）：成人向采集站，搜索走 wd 参数。
      id == 'senlin' ||
      id == 'zy155' ||
      // 奶香香 wd 被禁用，搜索走 suggest 在线接口（仅前 20 条，不翻页）。
      id == 'naixx' ||
      id == 'changzhang' ||
      id == 'heitao' ||
      // 魔都动漫 / 魔都里番（2026-12）：MacCMS 接口，搜索走 wd 参数。
      id == 'modu' ||
      id == 'modu-r18' ||
      id == 'taohua' ||
      id == '91md' ||
      id == 'shayu' ||
      // Giri动漫（2026-12）：纯 JSON 接口，搜索走 vod_name 参数。
      id == 'giri' ||
      // 苹果CMS 采集站（0.8.11）：网果的搜索页被 WAF 拦死（返回"安全验证"），
      // 没有在线搜索，所以不在这个列表里。
      id == 'huaguo' ||
      id == 'faguo' ||
      id == 'wuguo' ||
      // 黄果AI（2026-12）：在线搜索走 /api/search?q=，支持翻页。
      id == 'huangguoai' ||
      // 西瓜短剧（2026-12）：搜索走 /api/search?q=，支持翻页。
      id == 'xigua' ||
      // 番剧站（0.8.25）：MX动漫搜索只有一页 12 条；囧次元搜索可翻页。
      id == 'mxdm' ||
      id == 'jcydm';
  bool get pagedSearch => switch (id) {
    // 花果的搜索页不认 page 参数（第 2 页返回空结果），只给第一页。
    'huangju' ||
    '51duanju' ||
    'yeguo' ||
    'ezdmw' ||
    'sorani' ||
    'hema' ||
    'jinguo' ||
    '2048ai' ||
    '91dj' ||
    'relang' ||
    'senlin' ||
    'zy155' ||
    'changzhang' ||
    'heitao' ||
    'modu' ||
    'modu-r18' ||
    'taohua' ||
    '91md' ||
    'shayu' ||
    'giri' ||
    'huangguoai' ||
    'xigua' ||
    'faguo' ||
    'wuguo' ||
    'jcydm' => true,
    _ => false,
  };
  bool get searchSuggestions => id == 'hongguo';
  /// 站源在「选择站源」里的分组 id。
  ///
  /// 0.8.36 起黄果三个入口（剧场 / AI / 旧版）**各自独立**：
  /// 以前它们被合并成一个 `huangguo` 组，勾一次就把三个全选上，
  /// 用户没法区分哪个入口国内能访问、哪个不能。现在 [groupId] 恒等于 [id]，
  /// 想同时看多个入口就在弹窗里手动多选，聚合能力仍然保留。
  String get groupId => id;
  String get groupName => name;
  String get entryName => name;

  static const hongguo = SourceSite('hongguo', '红果', '短剧 · 漫剧 · AI 剧');
  static const huangdou = SourceSite('huangdou', '黄豆', '精选短剧');
  static const huangju = SourceSite('huangju', '黄剧', '热门 · 最新 · 分类短剧');
  static const duanju51 = SourceSite('51duanju', '51', '短剧 · 首页 · 榜单');
  static const yeguo = SourceSite('yeguo', '野果', '热播 · 全集正片校验');
  static const xiangjiao = SourceSite('xiangjiao', '香蕉', '热播 · 分集权限识别');
  static const ezdmw = SourceSite('ezdmw', 'E站', '动漫 · 新番 · 完结');
  // 青空次元（0.8.15）：番剧 / 剧场动画 / 特摄，纯 JSON 接口。
  static const sorani = SourceSite('sorani', '青空', '番剧 · 剧场 · 特摄');
  // 河马剧场（0.8.17）：网页只放出前 5 集，付费集走 App 门户接口取流。
  static const hema = SourceSite('hema', '河马', '短剧 · 全集合集');
  // 禁果（2026-12）：JSON API，详情标了付费但实测全站可播，按集取 m3u8。
  static const jinguo = SourceSite('jinguo', '禁果', '短剧 · 全站可播');
  // 2048AI（2026-12）：成人向 AI 短剧，JSON API，黑洞站源默认不展示。
  static const ai2048 = SourceSite('2048ai', '2048AI', '短剧 / 视频 · 成人向');
  // 91短剧 / 热浪短剧（2026-12）：成人向短剧，同一后端体系，黑洞默认不展示。
  static const dj91 = SourceSite('91dj', '91短剧', '短剧 · 成人向');
  static const relang = SourceSite('relang', '热浪', '短剧 · 成人向');
  // 森林资源（2026-12）：成人向采集站，大库分片快照源，黑洞默认不展示。
  static const senlin = SourceSite('senlin', '森林资源', '视频 · 成人向');
  // 155 / 奶香香（2026-12）：成人向采集站，大库分片快照源，黑洞默认不展示。
  // 筛选本地优先；奶香香接口大陆全灭，在线目录大陆可能不可用，靠本地缓存兜底。
  static const zy155 = SourceSite('zy155', '155资源', '视频 · 成人向');
  static const naixx = SourceSite('naixx', '奶香香', '视频 · 成人向');
  // 厂长资源（2026-12）：普通短剧采集站，43 个分类全接，逐集；在线目录不进快照。
  static const changzhang = SourceSite('changzhang', '厂长资源', '短剧 · 全集免费');
  static const heitao = SourceSite('heitao', '黑桃短剧', '短剧 · 成人向');
  // 魔都动漫（2026-12）：只接普通动漫五类；里番单独拆黑洞源，两边互不串。
  static const modu = SourceSite('modu', '魔都动漫', '日漫 · 国漫 · 剧场版');
  static const moduR18 = SourceSite('modu-r18', '魔都里番', '里番 · 成人向');
  // 桃花资源（2026-12）：成人向采集站，全分类全接，大库分片快照源，黑洞默认不展示。
  static const taohua = SourceSite('taohua', '桃花资源', '视频 · 成人向');
  // 91麻豆（2026-12）：国产传媒厂牌站，全分类全接，进远端快照，黑洞默认不展示。
  static const md91 = SourceSite('91md', '91麻豆', '传媒厂牌 · 成人向');
  // 鲨鱼资源（2026-12）：大池分片快照源，黑洞默认不展示。
  static const shayu = SourceSite('shayu', '鲨鱼资源', '视频 · 成人向');
  // Giri动漫（2026-12）：日番季番追更，纯 JSON 接口，无拼接广告。
  static const giri = SourceSite('giri', 'Giri动漫', '日番 · 季番追更');
  // 苹果CMS 采集站（0.8.11）。四个站都是整部剧一个视频，只有发果按集拆开。
  static const huaguo = SourceSite('huaguo', '花果', '短剧 · 花生短剧');
  static const wangguo = SourceSite('wangguo', '网果', '短剧 · 短剧网');
  static const faguo = SourceSite('faguo', '发果', '短剧 · 168 影院');
  static const wuguo = SourceSite('wuguo', '伍果', '短剧 · 五五短剧');
  // 番剧站（0.8.25）：按集拆分。MX动漫没有榜单入口（/label/top/、/top/、
  // /rank/ 全 404），囧次元的 label/hot 页有日漫榜与动漫剧场榜两张 paper 榜。
  static const mxdm = SourceSite('mxdm', 'MX动漫', '日漫 · 国漫 · 剧场版');
  static const jcydm = SourceSite('jcydm', '囧次元', '日漫 · 剧场 · 热搜榜');
  // 黄果三入口（0.8.36 拆开）：名字带「黄果」前缀，避免多选弹窗里
  // 只剩「剧场 / AI / 旧版」看不出属于哪个站；描述里给出主域名，
  // 方便用户按自己网络环境判断该试哪一个。
  static const huangguoVideo = SourceSite(
    'huangguo-video',
    '黄果剧场',
    '剧场入口 · huangguo.video',
  );
  static const huangguoAI = SourceSite(
    'huangguoai',
    '黄果AI',
    'AI 入口 · huangguoai.com / 多镜像',
  );
  static const xigua = SourceSite('xigua', '西瓜短剧', 'AI 短剧 · 成人向');
  static const cloudfront = SourceSite(
    'cloudfront',
    '黄果旧版',
    '旧 API 入口 · cloudfront.net',
  );

  /// 全部**已知**站源，含已下线但存档里可能出现的。
  ///
  /// 用途是"认名字"而不是"给用户选"：局域网同步、旧存档、下载记录里
  /// 出现 `xiangjiao:xxx` 时，[byId] 仍然能解析出「香蕉」而不是掉回红果。
  static const knownValues = [
    hongguo,
    huangdou,
    huangju,
    duanju51,
    yeguo,
    xiangjiao,
    ezdmw,
    sorani,
    hema,
    jinguo,
    ai2048,
    dj91,
    relang,
    senlin,
    zy155,
    naixx,
    changzhang,
    heitao,
    modu,
    moduR18,
    taohua,
    md91,
    shayu,
    giri,
    huaguo,
    wangguo,
    faguo,
    wuguo,
    mxdm,
    jcydm,
    huangguoVideo,
    huangguoAI,
    cloudfront,
    xigua,
  ];

  /// 当前**可用 / 可展示**的站源。
  ///
  /// 0.8.10 第三批：香蕉（[xiangjiao]）暂时下线。
  /// 用户反馈它的目录 / 搜索 / 详情整条链路都拿不到数据（客户端能做的
  /// 鉴权与 IPv4 兜底都试过了），留着入口只会让人以为"这个源坏了"，
  /// 所以先从可展示列表里摘掉 —— 不删代码、不动 native 侧，
  /// 等站点恢复把这一项加回下面的列表即可。
  static const values = allSourcesEnabled
      ? [
          hongguo,
          huangdou,
          huangju,
          duanju51,
          yeguo,
          ezdmw,
          sorani,
          hema,
          jinguo,
          ai2048,
          dj91,
          relang,
          senlin,
          zy155,
          naixx,
          changzhang,
          heitao,
          modu,
          moduR18,
          taohua,
          md91,
          shayu,
          giri,
          huaguo,
          wangguo,
          faguo,
          wuguo,
          mxdm,
          jcydm,
          huangguoVideo,
          huangguoAI,
          cloudfront,
          xigua,
        ]
      : [hongguo];
  /// 0.9.3：`allowsSource` / 列表过滤会在每次 build 里被调上千次，原来每次
  /// 都线性扫一遍 `values` / `knownValues`。改成预建集合与映射，O(1) 命中。
  static final Set<String> _availableIds = {
    for (final site in values) site.id,
  };
  static final Map<String, SourceSite> _knownById = {
    for (final site in knownValues) site.id: site,
  };
  static bool isAvailable(String id) => _availableIds.contains(id);
  static SourceSite byId(String id) => _knownById[id] ?? hongguo;

  /// 「黑洞」站源（0.8.15 第二批）。
  ///
  /// 0.9.0 起从「开关」改成**互斥作用域**（见 [SourceScope]）：
  /// 同一时刻只能看到普通站源**或**黑洞站源，不会混在一起。
  /// 不展示时它们只是**不出现在站源列表里**（也就不会被拉目录 / 搜索），
  /// 已经下载或历史记录里指向它们的剧集仍然能播 ——
  /// 因此判定放在 `LocalStore.sources`，**不要**塞进 `isAvailable`。
  static const blackholeIds = {
    'huangdou',
    'huangju',
    '51duanju',
    'yeguo',
    // 禁果（2026-12）：内容与 51 / 黄果同类，沿用黑洞开关，默认不展示。
    'jinguo',
    // 2048AI（2026-12）：成人向内容，沿用黑洞开关，默认不展示。
    '2048ai',
    // 91短剧 / 热浪短剧（2026-12）：成人向内容，沿用黑洞开关，默认不展示。
    '91dj',
    'relang',
    'senlin',
    'zy155',
    'naixx',
    'heitao',
    'modu-r18',
    'taohua',
    '91md',
    'shayu',
    // 黄果三入口（剧场 / AI / 旧版）都算黑洞；0.8.36 起它们展示上已拆开，
    // 但开关仍共用一个「黑洞」口令，避免用户只开一个却漏掉另外两个。
    'huangguo-video',
    'huangguoai',
    'cloudfront',
    'xigua',
  };

  static bool isBlackhole(String id) => blackholeIds.contains(id);

  /// 已隐藏的站源（0.8.25）：青空（[sorani]）。
  ///
  /// 上游强制登录 + 验证码，绕不过去，播放恒报「该分集暂无可用播放地址」，
  /// 留着入口只会让人以为这个源坏了。用户要求**只隐藏不删除**：
  /// 代码、native 侧、已下载与历史记录全部保留。
  ///
  /// 判定放在 `LocalStore.sources`（与黑洞同一处），**不要**塞进
  /// `isAvailable` —— 否则 `allowsSource` 会连带把历史记录、收藏、
  /// 已下载的 `sorani:` 剧集一起过滤掉，变成"点开就消失"。
  /// 想恢复：从集合里删掉这一项即可，别的地方不用动。
  static const hiddenIds = {'sorani'};

  static bool isHidden(String id) => hiddenIds.contains(id);

  /// 可展示的站源全集：从 [values] 里去掉 [hiddenIds]。
  ///
  /// 展示侧（站源列表 / 首页弹窗 / 分组 / 站源管理）统一用它，
  /// 权限判定与存档解析仍用 [values] / [knownValues] —— 否则隐藏会把
  /// 历史记录、收藏与已下载剧集一起吞掉。
  /// 0.9.3：结果固定，建一次复用（只读）。`LocalStore.sources` / 首页每次
  /// build 都会取它，原来每次都现过滤一个新 List。
  static final List<SourceSite> _displayValues = List.unmodifiable(
    values.where((site) => !isHidden(site.id)),
  );
  static List<SourceSite> get displayValues => _displayValues;

  /// 开启「黑洞」站源需要的口令（0.8.16）。
  ///
  /// **这不是安全边界**：口令是客户端常量，翻源码就能看到。它只是把入口
  /// 从「随手一点就开」变成「得知道口令」，免得普通用户误开这一批站源。
  /// 切回普通站源不需要口令。
  ///
  /// 0.9.0 起：口令只在**第一次**切进黑洞时问一次，之后同一个用户档
  /// 反复往返切换都不再问（[SourceScope] 的 `unlocked` 位）。
  static const blackholePassword = 'github-zhenguojianTV';
}

/// 站源作用域（0.9.0）：普通 / 黑洞，**互斥**。
///
/// 取代 0.8.15 的 `blackhole` 布尔开关 —— 那个开关是"多出来一批"的语义，
/// 打开后普通站源和黑洞站源混在同一个列表里；用户要求两批站源分开放，
/// 切到黑洞就只看到黑洞，切回来就只看到普通站源。
enum SourceScope {
  normal('normal'),
  blackhole('blackhole');

  const SourceScope(this.id);

  /// 落盘用的字符串值（`LocalStore` 快照里存的就是它）。
  final String id;

  /// 解析持久化值；老存档里 `blackhole: true/false` 的布尔时代
  /// 由 `LocalStore` 单独兼容，这里只认新值。
  static SourceScope parse(String? raw) =>
      raw == blackhole.id ? blackhole : normal;
}

class SourceGroup {
  const SourceGroup(this.id, this.name, this.sources);
  final String id;
  final String name;
  final List<SourceSite> sources;

  static List<SourceGroup> fromSources(Iterable<SourceSite> sources) {
    final groups = <String, List<SourceSite>>{};
    for (final source in sources) {
      (groups[source.groupId] ??= []).add(source);
    }
    return [
      for (final group in groups.entries)
        SourceGroup(group.key, group.value.first.groupName, group.value),
    ];
  }
}

class CatalogCategory {
  const CatalogCategory(this.id, this.name, {this.local = false});
  static const all = CatalogCategory('', '全部');
  final String id;
  final String name;
  final bool local;
  factory CatalogCategory.fromJson(Map<String, dynamic> json) =>
      CatalogCategory(
        json['id'] as String? ?? '',
        json['name'] as String? ?? '全部',
      );
}

/// 远端剧集快照的一个分片（大站源按分类 / 时间段拆开单独下载）。
///
/// [source] + [partId] 唯一标识一片，同步时以 `source/partId` 的形式
/// 传回原生（`catalogParts`）；[label] 是给用户看的名字，[count] 是
/// 这片的条数，[size] 是下载字节数，[downloaded] 表示本机已经有这一片。
class CatalogSnapshotShard {
  const CatalogSnapshotShard({
    required this.source,
    required this.partId,
    this.label = '',
    this.count = 0,
    this.size = 0,
    this.downloaded = false,
  });

  final String source;
  final String partId;
  final String label;
  final int count;
  final int size;
  final bool downloaded;

  /// 传给原生的分片标识，契约格式 `source/partId`。
  String get key => '$source/$partId';

  /// 显示名：原生没给 label 时退回 partId，别留一行空白。
  String get displayLabel => label.isNotEmpty ? label : partId;

  factory CatalogSnapshotShard.fromJson(Map<String, dynamic> json) {
    final count = intValue(json['count']);
    final size = intValue(json['size']);
    return CatalogSnapshotShard(
      source: json['source'] as String? ?? '',
      partId: json['partId'] as String? ?? '',
      label: json['label'] as String? ?? '',
      count: count < 0 ? 0 : count,
      size: size < 0 ? 0 : size,
      downloaded: json['downloaded'] == true,
    );
  }
}

/// 远端剧集快照的索引摘要（0.8.20）。
///
/// 站源管理页的「同步远程数据源」按钮靠它显示两件事：
/// **远端那份剧库是什么时候生成的**，以及本机是不是已经吃到了这一版。
/// 只包含索引里的元信息，不含任何剧集正文 —— 读它只花几 KB。
class CatalogSnapshotInfo {
  const CatalogSnapshotInfo({
    this.generatedAt,
    this.appliedAt,
    this.appliedGeneratedAt,
    this.counts = const {},
    this.route = '',
    this.shards = const [],
  });

  /// 远端这一版快照的生成时间。内容没变时不会前进（CI 会沿用上一版时间）。
  final DateTime? generatedAt;

  /// 本机最后一次真正把快照灌进剧库的时间。
  final DateTime? appliedAt;

  /// 本机已经灌过的那一版；与 [generatedAt] 相同即"已是最新"。
  final DateTime? appliedGeneratedAt;

  /// 各站源在快照里的条数（已按这份构建可用的站源过滤）。
  final Map<String, int> counts;

  /// 这份 index 实际来自哪条线路（多线路取最新时记录），排查缓存滞后用。
  final String route;

  /// 可单独选择同步的分片。旧原生 / 旧索引没有这个字段时为空，
  /// 同步走原来的整源流程。
  final List<CatalogSnapshotShard> shards;

  int get total => counts.values.fold(0, (sum, count) => sum + count);

  int get sourceCount => counts.length;

  /// 本机已经吃过远端这一版。两边都为空时按"未同步"处理。
  bool get upToDate =>
      generatedAt != null && appliedGeneratedAt == generatedAt;

  factory CatalogSnapshotInfo.fromJson(Map<String, dynamic> json) {
    DateTime? parse(Object? value) =>
        value is String && value.isNotEmpty ? DateTime.tryParse(value) : null;
    final counts = <String, int>{};
    final raw = json['counts'];
    if (raw is Map) {
      raw.forEach((key, value) {
        if (key is String) counts[key] = intValue(value);
      });
    }
    final shards = <CatalogSnapshotShard>[];
    final rawShards = json['shards'];
    if (rawShards is List) {
      for (final row in rawShards) {
        if (row is! Map) continue;
        final shard = CatalogSnapshotShard.fromJson(
          Map<String, dynamic>.from(row),
        );
        // 没有 source / partId 的片拼不出 catalogParts 标识，丢弃，
        // 不能让它进选择框变成点了也同步不了的一行。
        if (shard.source.isEmpty || shard.partId.isEmpty) continue;
        shards.add(shard);
      }
    }
    return CatalogSnapshotInfo(
      generatedAt: parse(json['generatedAt']),
      appliedAt: parse(json['appliedAt']),
      appliedGeneratedAt: parse(json['appliedGeneratedAt']),
      counts: counts,
      route: json['route'] as String? ?? '',
      shards: shards,
    );
  }
}

int intValue(Object? value) =>
    value is num ? value.toInt() : int.tryParse('$value') ?? 0;

class Drama {
  const Drama({
    required this.id,
    required this.source,
    required this.title,
    this.sourceId = '',
    this.description = '',
    this.cover = '',
    this.episodes = 0,
    this.category = '',
    bool? vip,
    this.heat = '',
    this.views = '',
    this.score = '',
    this.remark = '',
    this.onlineDate = '',
    this.tags = const [],
    this.releaseStatus = '',
  }) : vipStatus = vip;
  final String id;
  final String source;
  final String sourceId;
  final String title;
  final String description;
  final String cover;
  final int episodes;
  final String category;
  final bool? vipStatus;
  bool get vip => vipStatus == true;
  final String heat;
  final String views;
  final String score;
  final String remark;
  final String onlineDate;
  final List<String> tags;
  final String releaseStatus;
  String get releaseLabel => switch (releaseStatus) {
    'finished' || 'completed' || '完结' || '已完结' => '已完结',
    'ongoing' || '连载' || '连载中' => '连载中',
    _ => '状态未知',
  };

  /// 卡片角标：只认集数状态形态的 remark（更新至X集 / 全X集 / 已完结），
  /// 热度、清晰度之类 remark 不上卡片，免得角标和集数打架。
  String get episodeBadge {
    final text = remark.trim();
    if (text.isEmpty || text.length > 12) return '';
    return RegExp(
          r'^(更新至|更新到|全\s*\d+\s*集|共\s*\d+\s*集|\d+\s*集全|全集|已完结|完结|连载中?|大结局)',
        ).hasMatch(text)
        ? text
        : '';
  }

  factory Drama.fromJson(Map<String, dynamic> json) => Drama(
    id: json['id'] as String? ?? '',
    source: json['source'] as String? ?? 'hongguo',
    sourceId: json['sourceId'] as String? ?? '',
    title: json['title'] as String? ?? '短剧',
    description: json['description'] as String? ?? '',
    cover: json['cover'] as String? ?? '',
    episodes: intValue(json['episodes']),
    category: json['category'] as String? ?? '',
    vip: json['vip'] == true
        ? true
        : json['vip'] == false &&
              (json['source'] != 'huangdou' ||
                  intValue(json['metadataSchema']) >= 1)
        ? false
        : null,
    heat: json['heat']?.toString() ?? '',
    views: json['views']?.toString() ?? '',
    score: json['score']?.toString() ?? '',
    remark: json['remark']?.toString() ?? '',
    onlineDate: json['onlineDate'] as String? ?? '',
    tags: (json['tags'] as List? ?? const []).whereType<String>().toList(),
    releaseStatus: json['releaseStatus'] as String? ?? '',
  );
  Map<String, dynamic> toJson() => {
    'metadataSchema': 1,
    'id': id,
    'source': source,
    'sourceId': sourceId,
    'title': title,
    'description': description,
    'cover': cover,
    'episodes': episodes,
    'category': category,
    'vip': vipStatus,
    'heat': heat,
    'views': views,
    'score': score,
    'remark': remark,
    'onlineDate': onlineDate,
    'tags': tags,
    'releaseStatus': releaseStatus,
  };

  Drama merge(Drama fresh) {
    if (id != fresh.id) return fresh;
    const genericCategories = {
      '短剧',
      '真人剧',
      '漫剧',
      'AI剧',
      'AI 剧',
      'AI短剧',
      'AI 短剧',
      'AI漫剧',
      'AI 漫剧',
    };
    return Drama(
      id: id,
      source: fresh.source.isEmpty ? source : fresh.source,
      sourceId: fresh.sourceId.isEmpty ? sourceId : fresh.sourceId,
      title: fresh.title.isEmpty || fresh.title == '短剧' ? title : fresh.title,
      description: fresh.description.isEmpty ? description : fresh.description,
      cover: fresh.cover.isEmpty ? cover : fresh.cover,
      episodes: fresh.episodes > 0 ? fresh.episodes : episodes,
      category:
          fresh.category.isEmpty ||
              genericCategories.contains(fresh.category) &&
                  category.isNotEmpty &&
                  !genericCategories.contains(category)
          ? category
          : fresh.category,
      vip: fresh.vipStatus ?? vipStatus,
      heat: fresh.heat.isEmpty ? heat : fresh.heat,
      views: fresh.views.isEmpty ? views : fresh.views,
      score: fresh.score.isEmpty ? score : fresh.score,
      remark: fresh.remark.isEmpty ? remark : fresh.remark,
      onlineDate: fresh.onlineDate.isEmpty ? onlineDate : fresh.onlineDate,
      tags: fresh.tags.isEmpty ? tags : fresh.tags,
      releaseStatus:
          fresh.releaseStatus.isEmpty || fresh.releaseStatus == 'unknown'
          ? releaseStatus
          : fresh.releaseStatus,
    );
  }
}

class Episode {
  Episode(this.raw, int fallback)
    : id = raw['id'] as String? ?? '',
      title = raw['title'] as String? ?? '第$fallback集',
      number = intValue(raw['currentEpisode']) > 0
          ? intValue(raw['currentEpisode'])
          : fallback,
      vip = raw['vip'] == true;
  final Map<String, dynamic> raw;
  final String id;
  final String title;
  final int number;
  final bool vip;
}

class DramaDetail {
  DramaDetail(this.drama, this.episodes, {this.warning = ''});
  final Drama drama;
  final List<Episode> episodes;
  final String warning;
  factory DramaDetail.fromJson(Map<String, dynamic> json) {
    final rows = json['chapters'] as List? ?? const [];
    return DramaDetail(
      Drama.fromJson(Map<String, dynamic>.from(json['drama'] as Map)),
      [
        for (var i = 0; i < rows.length; i++)
          Episode(Map<String, dynamic>.from(rows[i] as Map), i + 1),
      ],
      warning: json['warning'] as String? ?? '',
    );
  }
}

class CatalogPage {
  CatalogPage(
    this.items, {
    this.hasMore = false,
    this.warning = '',
    this.page = 1,
    this.fresh = false,
    this.total = 0,
  });
  final List<Drama> items;
  final int total;
  final bool hasMore;
  final String warning;
  final int page;
  final bool fresh;
  factory CatalogPage.fromJson(Map<String, dynamic> json) => CatalogPage(
    [
      for (final row in json['items'] as List? ?? const [])
        Drama.fromJson(Map<String, dynamic>.from(row as Map)),
    ],
    hasMore: json['hasMore'] == true,
    warning: json['warning'] as String? ?? '',
    page: intValue(json['page']) > 0 ? intValue(json['page']) : 1,
    fresh: json['fresh'] == true,
    total: intValue(json['total']),
  );
}

/// 首页舞台聚合（原生一次回计数+每类前4+轮播候选），Dart 不持整库。
class StageData {
  const StageData({
    this.total = 0,
    this.counts = const {},
    this.sections = const {},
    this.billboard = const [],
    this.label = '推荐',
  });
  final int total;
  final Map<String, int> counts;
  final Map<String, List<Drama>> sections;
  final List<Drama> billboard;
  final String label;
  factory StageData.fromJson(Map<String, dynamic> json) => StageData(
    total: intValue(json['total']),
    counts: {
      for (final e in (json['counts'] as Map? ?? const {}).entries)
        '${e.key}': intValue(e.value),
    },
    sections: {
      for (final e in (json['sections'] as Map? ?? const {}).entries)
        '${e.key}': [
          for (final row in e.value as List? ?? const [])
            Drama.fromJson(Map<String, dynamic>.from(row as Map)),
        ],
    },
    billboard: [
      for (final row in json['billboard'] as List? ?? const [])
        Drama.fromJson(Map<String, dynamic>.from(row as Map)),
    ],
    label: json['label'] as String? ?? '推荐',
  );
}

class PlaybackPlan {
  const PlaybackPlan({
    required this.url,
    this.headers = const {},
    this.decryptionKey = '',
    this.quality = 0,
    this.qualities = const [],
    this.session = '',
    this.prefetchedBytes = 0,
    this.expiresAt = 0,
    this.routeIndex = 0,
    this.routeCount = 1,
    this.local = false,
    this.danmakuId = '',
    this.source = '',
  });
  final String url;
  final Map<String, String> headers;
  final String decryptionKey;
  final int quality;
  final List<int> qualities;
  final String session;
  final int prefetchedBytes;
  final int expiresAt;
  final int routeIndex;
  final int routeCount;
  final bool local;

  /// 弹幕（0.8.11）：只有红果会返回这个 id，其余站源为空字符串。
  /// 为空表示本集没有弹幕可看，播放器据此隐藏弹幕开关。
  final String danmakuId;

  /// 取流通道（11-23）：红果 "app" = App 接口（可能加密高清），
  /// "web" = 官网网页公开片源（明文 360P）。其余站源为空。前端据此区分来源。
  final String source;
  bool get hasAlternative => session.isNotEmpty && routeIndex + 1 < routeCount;
  bool get supportsDanmaku => !local && session.isNotEmpty && danmakuId.isNotEmpty;
  factory PlaybackPlan.fromJson(Map<String, dynamic> json) => PlaybackPlan(
    url: json['url'] as String? ?? '',
    local: json['local'] == true,
    headers: (json['headers'] as Map? ?? {}).map(
      (key, value) => MapEntry(key.toString(), value.toString()),
    ),
    decryptionKey: json['decryptionKey'] as String? ?? '',
    quality: intValue(json['quality']),
    qualities: (json['qualities'] as List? ?? []).map(intValue).toSet().toList()
      ..sort((a, b) => b.compareTo(a)),
    session: json['session'] as String? ?? '',
    prefetchedBytes: intValue(json['prefetchedBytes']),
    expiresAt: intValue(json['expiresAt']),
    routeIndex: intValue(json['routeIndex']),
    routeCount: intValue(json['routeCount']) > 0
        ? intValue(json['routeCount'])
        : 1,
    danmakuId: json['danmakuId'] as String? ?? '',
    source: json['source'] as String? ?? '',
  );
}

class WatchEntry {
  WatchEntry({
    required this.drama,
    required this.episode,
    required this.position,
    required this.duration,
    required this.updatedAt,
  });
  final Drama drama;
  final int episode;
  final double position;
  final double duration;
  final DateTime updatedAt;
  bool get finished => duration > 1 && position >= duration - 1;
  Map<String, dynamic> toJson() => {
    'drama': drama.toJson(),
    'episode': episode,
    'position': position,
    'duration': duration,
    'updatedAt': updatedAt.toIso8601String(),
  };
  factory WatchEntry.fromJson(Map<String, dynamic> json) => WatchEntry(
    drama: Drama.fromJson(Map<String, dynamic>.from(json['drama'] as Map)),
    episode: intValue(json['episode']),
    position: (json['position'] as num?)?.toDouble() ?? 0,
    duration: (json['duration'] as num?)?.toDouble() ?? 0,
    updatedAt:
        DateTime.tryParse(json['updatedAt'].toString()) ?? DateTime(2000),
  );
}

class DownloadJob {
  const DownloadJob({
    required this.id,
    required this.drama,
    required this.episode,
    required this.state,
    this.bytes = 0,
    this.total = 0,
    this.progress = 0,
    this.quality = 0,
    this.actualQuality = 0,
    this.error = '',
    this.created = 0,
    this.revision = 0,
    this.archived = false,
    this.file = '',
  });
  final int created;
  final int revision;
  final bool archived;

  /// 任务目录里的视频文件名：直链是 `media.mp4`，HLS 分片包是 `index.m3u8`
  /// （0.8.47 起下载完成后由 [MediaLibrary] 自动重封装成 `media.mp4`）。
  final String file;
  final String id;
  final Drama drama;
  final Episode episode;
  final String state;
  final int bytes;
  final int total;
  final double progress;
  final int quality;
  final int actualQuality;
  final String error;
  bool get completed => state == 'completed';
  bool get active => state == 'queued' || state == 'downloading';
  bool get resumable => state == 'paused' || state == 'failed';
  /// 已下载但仍是 HLS 分片包，等待自动合并为 MP4。
  bool get needsMp4 => completed && file == 'index.m3u8';
  String get stateLabel => switch (state) {
    'queued' => '等待下载',
    'downloading' => '正在下载',
    'paused' => '已暂停',
    'failed' => '下载失败',
    'completed' => '已下载',
    'removing' => '正在取消',
    _ => '等待更新',
  };
  factory DownloadJob.fromJson(Map<String, dynamic> value) => DownloadJob(
    id: value['id'] as String? ?? '',
    drama: Drama.fromJson(Map<String, dynamic>.from(value['drama'] as Map)),
    episode: Episode(
      Map<String, dynamic>.from(value['chapter'] as Map),
      intValue(value['index']),
    ),
    state: value['state'] as String? ?? 'failed',
    bytes: intValue(value['bytes']),
    total: intValue(value['total']),
    progress: ((value['progress'] as num?)?.toDouble() ?? 0).clamp(0, 1),
    quality: intValue(value['quality']),
    actualQuality: intValue(value['actualQuality']),
    error: value['error'] as String? ?? '',
    created: intValue(value['created']),
    revision: intValue(value['revision']),
    archived: value['archived'] == true,
    file: value['file'] as String? ?? '',
  );
}

List<Map<String, dynamic>> readJsonList(String? value) {
  try {
    return (jsonDecode(value ?? '[]') as List)
        .whereType<Map>()
        .map((row) => Map<String, dynamic>.from(row))
        .toList();
  } catch (_) {
    return [];
  }
}

/// 一轮远端快照同步的结果。失败必须显形：区分已是最新 / 部分失败 /
/// 全部失败，不再统一报「没有新版本」掩盖下载或校验失败。
class CatalogSnapshotSyncResult {
  const CatalogSnapshotSyncResult({
    this.changed = false,
    this.upToDate = false,
    this.updated = const [],
    this.failed = const [],
    this.failure = '',
    this.route = '',
    this.failures = const {},
    this.fallback = const [],
  });

  final bool changed;
  final bool upToDate;
  final List<String> updated;
  final List<String> failed;
  final String failure;
  final String route;
  final Map<String, String> failures;
  final List<String> fallback;

  factory CatalogSnapshotSyncResult.fromJson(Map<String, dynamic> json) {
    List<String> strings(Object? value) => value is List
        ? [for (final item in value) if (item is String) item]
        : const [];
    return CatalogSnapshotSyncResult(
      changed: json['changed'] == true,
      upToDate: json['upToDate'] == true,
      updated: strings(json['updated']),
      failed: strings(json['failed']),
      failure: json['failure'] as String? ?? '',
      route: json['route'] as String? ?? '',
      failures: json['failures'] is Map
          ? {
              for (final e in (json['failures'] as Map).entries)
                if (e.key is String && e.value is String)
                  e.key as String: e.value as String,
            }
          : const {},
      fallback: strings(json['fallback']),
    );
  }
}

class CatalogSnapshotProgress {
  const CatalogSnapshotProgress({
    this.running = false,
    this.done = 0,
    this.total = 0,
    this.bytes = 0,
    this.totalBytes = 0,
    this.updated = 0,
    this.failed = 0,
  });
  final bool running;
  final int done;
  final int total;
  final int bytes;
  final int totalBytes;
  final int updated;
  final int failed;
  factory CatalogSnapshotProgress.fromJson(Map<String, dynamic> json) {
    int n(String k) => json[k] is num ? (json[k] as num).toInt() : 0;
    return CatalogSnapshotProgress(
      running: json['running'] == true,
      done: n('done'),
      total: n('total'),
      bytes: n('bytes'),
      totalBytes: n('totalBytes'),
      updated: n('updated'),
      failed: n('failed'),
    );
  }
}
