import 'dart:async';
import 'dart:convert';

import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/local_profiles.dart';
import 'package:duanju_app/local_snapshot.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/main.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/source_status.dart';
import 'package:duanju_app/sources_screen.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

class SourceFixtureRepository extends FixtureRepository {
  final statuses = <String, SourceStatus>{};
  final operations = <String>[];
  final statusRequests = <String>[];
  Completer<SourceStatus>? pending;

  @override
  bool get supportsSourceManagement => true;

  @override
  Future<SourceStatus> sourceStatus(String source) async {
    statusRequests.add(source);
    return statuses[source] ??
        SourceStatus.fromJson({
          'source': source,
          'count': 3,
          'page': 2,
          'hasMore': true,
        });
  }

  @override
  Future<SourceStatus> startSourceJob(
    String source,
    String operation, {
    Drama? drama,
  }) async {
    operations.add('$source:$operation');
    if (pending != null) return pending!.future;
    return statuses[source] = SourceStatus.fromJson({
      'source': source,
      'count': 3,
      'running': true,
      'operation': operation,
      'stage': '查找新剧',
    });
  }

  @override
  Future<SourceStatus> cancelSourceJob(String source) async {
    operations.add('$source:cancel');
    return statuses[source] = SourceStatus.fromJson({
      'source': source,
      'count': 3,
      'running': false,
      'stage': '已停止',
    });
  }
}

/// 剧集快照手动同步用（0.8.20）：只统计调用次数，不碰网络。
class SnapshotFixtureRepository extends SourceFixtureRepository {
  int infoReads = 0;
  int syncCalls = 0;
  List<String> lastSources = const [];
  List<String> lastParts = const [];

  /// 非空时索引带分片，同步前应先弹分片选择框。
  List<CatalogSnapshotShard> shards = const [];

  @override
  Future<CatalogSnapshotInfo?> catalogSnapshotInfo() async {
    infoReads++;
    return CatalogSnapshotInfo(
      generatedAt: DateTime.utc(2026, 11, 2, 2, 30),
      counts: const {'hongguo': 7, 'huangju': 5},
      shards: shards,
    );
  }

  @override
  Future<CatalogSnapshotSyncResult> syncCatalogSnapshot({
    List<String> sources = const [],
    bool force = false,
    List<String> parts = const [],
  }) async {
    syncCalls++;
    lastSources = sources;
    lastParts = parts;
    return const CatalogSnapshotSyncResult(changed: true);
  }
}

/// 0.8.36：按站源清除本机数据用。
class ClearFixtureRepository extends SourceFixtureRepository {
  final cleared = <String>[];

  @override
  Future<SourceLocalDataClearResult> clearSourceLocalData(String source) async {
    cleared.add(source);
    return SourceLocalDataClearResult(
      source: source,
      catalogKeys: 3,
      detailKeys: 2,
      mediaFiles: 4,
    );
  }
}

void main() {
  // 0.8.10 第三批：香蕉（xiangjiao）暂时下线。
  //
  // 用户口径是"整个香蕉源暂时屏蔽掉不展示"：入口不能再出现，但旧存档、
  // 局域网同步、下载记录里已经存在的 `xiangjiao:xxx` 仍然要能解析出名字，
  // 否则会掉回红果、变成"未知站源"。恢复时把 xiangjiao 加回
  // SourceSite.values 即可，这条断言就是那时要改的地方。
  test('retired source stays resolvable but is not selectable', () {
    expect(SourceSite.knownValues.map((source) => source.id), contains('xiangjiao'));
    expect(SourceSite.values.map((source) => source.id), isNot(contains('xiangjiao')));
    expect(SourceSite.isAvailable('xiangjiao'), isFalse);
    expect(SourceSite.byId('xiangjiao').name, '香蕉');
  });

  test('source picker labels include anime and short-drama sources', () {
    final sources = {
      for (final source in SourceSite.knownValues) source.id: source,
    };
    expect(sources.keys, containsAll(['yeguo', 'xiangjiao', 'ezdmw']));
    expect(sources['yeguo']?.name, '野果');
    expect(sources['xiangjiao']?.name, '香蕉');
    expect(sources['51duanju']?.name, '51');
    expect(sources['huangguo-video']?.name, '黄果剧场');
    expect(sources['huangguoai']?.name, '黄果AI');
    expect(sources['cloudfront']?.name, '黄果旧版');
    expect(sources['huangguo-video']?.groupId, 'huangguo-video');
    expect(sources['huangguoai']?.groupId, 'huangguoai');
    expect(sources['cloudfront']?.groupId, 'cloudfront');
    expect(sources['yeguo']?.onlineSearch, isTrue);
    expect(sources['yeguo']?.pagedSearch, isTrue);
    expect(sources['xiangjiao']?.onlineSearch, isTrue);
    expect(sources['ezdmw']?.name, 'E站');
    expect(sources['ezdmw']?.onlineSearch, isTrue);
    expect(sources['ezdmw']?.pagedSearch, isTrue);
    // 黄果AI 2026-12 接入在线搜索（/api/search?q=），支持翻页。
    expect(sources['huangguoai']?.onlineSearch, isTrue);
    expect(sources['huangguoai']?.pagedSearch, isTrue);
    // 没有在线搜索能力的站源不能冒充在线搜索：黄豆 / 黄果剧场 / 黄果旧版。
    for (final id in ['huangdou', 'huangguo-video', 'cloudfront']) {
      expect(sources[id]?.onlineSearch, isFalse, reason: '$id 没有在线搜索');
    }
  });

  // 0.8.11：新增四个苹果CMS 采集站。它们共用一套适配器，差异只在路由配置里，
  // 但搜索能力不一样 —— 网果的搜索页被 WAF 拦死，花果的搜索页不认 page，
  // 这两条如果哪天被"顺手统一"了，用户点搜索就会看到一个空列表或重复的第一页。
  test('apple cms sources declare their real search capabilities', () {
    final sources = {
      for (final source in SourceSite.knownValues) source.id: source,
    };
    for (final id in ['huaguo', 'wangguo', 'faguo', 'wuguo']) {
      expect(SourceSite.isAvailable(id), isTrue, reason: '$id 应可选');
    }
    expect(sources['huaguo']?.name, '花果');
    expect(sources['wangguo']?.name, '网果');
    expect(sources['faguo']?.name, '发果');
    expect(sources['wuguo']?.name, '伍果');

    expect(sources['huaguo']?.onlineSearch, isTrue);
    expect(sources['huaguo']?.pagedSearch, isFalse);
    expect(sources['wangguo']?.onlineSearch, isFalse);
    expect(sources['faguo']?.onlineSearch, isTrue);
    expect(sources['faguo']?.pagedSearch, isTrue);
    expect(sources['wuguo']?.onlineSearch, isTrue);
    expect(sources['wuguo']?.pagedSearch, isTrue);
  });

  // 0.8.17：河马剧场。
  //
  // 它不是黑洞源（不需要口令就能看到），搜索走站点自己的 /seo/video/6007，
  // index 就是页码，所以 onlineSearch / pagedSearch 都是 true。
  // 播放侧有个容易踩的点：网页只放出前 5 集，付费集要走 App 门户接口取流 ——
  // 这里只断言客户端可见的站源属性，取流链路由 native 侧单测覆盖。
  test('hema source is selectable and searchable', () {
    expect(SourceSite.isAvailable('hema'), isTrue);
    expect(SourceSite.isBlackhole('hema'), isFalse);
    final hema = SourceSite.byId('hema');
    expect(hema.name, '河马');
    expect(hema.onlineSearch, isTrue);
    expect(hema.pagedSearch, isTrue);
  });

  // 2026-12：禁果短剧。与 51 / 黄果同类，归黑洞源（默认不展示），
  // 但站源本身可见、可搜索、可分页，历史记录里的 jinguo: 也能认出来。
  test('jinguo source is registered as a blackhole source', () {
    expect(SourceSite.isAvailable('jinguo'), isTrue);
    expect(SourceSite.isBlackhole('jinguo'), isTrue);
    expect(SourceSite.isHidden('jinguo'), isFalse);
    final jinguo = SourceSite.byId('jinguo');
    expect(jinguo.name, '禁果');
    expect(jinguo.onlineSearch, isTrue);
    expect(jinguo.pagedSearch, isTrue);
  });

  // 2026-12：2048AI 成人向 AI 短剧。归黑洞源（默认不展示），
  // 可搜索、可分页，历史记录里的 2048ai: 也能认出来。
  test('2048ai source is registered as a blackhole source', () {
    expect(SourceSite.isAvailable('2048ai'), isTrue);
    expect(SourceSite.isBlackhole('2048ai'), isTrue);
    expect(SourceSite.isHidden('2048ai'), isFalse);
    final ai2048 = SourceSite.byId('2048ai');
    expect(ai2048.name, '2048AI');
    expect(ai2048.onlineSearch, isTrue);
    expect(ai2048.pagedSearch, isTrue);
  });

  // 2026-12：91短剧 / 热浪短剧成人向短剧。归黑洞源（默认不展示），
  // 可搜索、可分页，历史记录里的 91dj: / relang: 也能认出来。
  test('91dj and relang sources are registered as blackhole sources', () {
    for (final id in ['91dj', 'relang']) {
      expect(SourceSite.isAvailable(id), isTrue, reason: '$id 应可选');
      expect(SourceSite.isBlackhole(id), isTrue);
      expect(SourceSite.isHidden(id), isFalse);
      final site = SourceSite.byId(id);
      expect(site.onlineSearch, isTrue);
      expect(site.pagedSearch, isTrue);
    }
    expect(SourceSite.byId('91dj').name, '91短剧');
    expect(SourceSite.byId('relang').name, '热浪');
  });

  // 2026-12：森林资源成人向采集站，大库分片快照源。
  // 归黑洞源（默认不展示），可搜索、可分页。
  test('senlin source is registered as a blackhole source', () {
    expect(SourceSite.isAvailable('senlin'), isTrue);
    expect(SourceSite.isBlackhole('senlin'), isTrue);
    expect(SourceSite.isHidden('senlin'), isFalse);
    final senlin = SourceSite.byId('senlin');
    expect(senlin.name, '森林资源');
    expect(senlin.onlineSearch, isTrue);
    expect(senlin.pagedSearch, isTrue);
  });

  // 0.8.25：接入两个番剧站（MX动漫 / 囧次元），并把青空隐藏。
  //
  // 青空的隐藏走 [SourceSite.hiddenIds]（与黑洞同一处过滤），**不能**塞进
  // `isAvailable` —— 否则老存档里 `sorani:` 的历史记录与已下载剧集会被
  // `allowsSource` 连带过滤掉，用户看到的是"收藏里的剧凭空消失"。
  test('anime sources are selectable and sorani is hidden only', () {
    // 本地默认构建只有红果，多站源断言按约定包一层。
    if (!allSourcesEnabled) return;
    for (final id in ['mxdm', 'jcydm']) {
      expect(SourceSite.isAvailable(id), isTrue, reason: '$id 应可选');
      expect(SourceSite.isBlackhole(id), isFalse);
      expect(SourceSite.isHidden(id), isFalse);
    }
    expect(SourceSite.byId('mxdm').name, 'MX动漫');
    expect(SourceSite.byId('jcydm').name, '囧次元');
    // 囧次元搜索可翻页；MX动漫的搜索只有一页 12 条。
    expect(SourceSite.byId('jcydm').onlineSearch, isTrue);
    expect(SourceSite.byId('jcydm').pagedSearch, isTrue);
    expect(SourceSite.byId('mxdm').onlineSearch, isTrue);
    expect(SourceSite.byId('mxdm').pagedSearch, isFalse);

    expect(SourceSite.isHidden('sorani'), isTrue);
    // 隐藏不等于下线：`isAvailable` 必须仍为 true，历史 / 下载才能继续播。
    expect(SourceSite.isAvailable('sorani'), isTrue);
    expect(SourceSite.byId('sorani').name, '青空');
  });

  test('hidden sources are filtered from store display but stay playable', () async {
    if (!allSourcesEnabled) return;
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    // 遍历整个 hiddenIds 而不是写死某个 id：以后隐藏 / 恢复站源时，
    // 这条用例都会自动覆盖，不需要同步改断言。隐藏只影响展示，权限仍放行。
    for (final id in SourceSite.hiddenIds) {
      expect(
        store.sources.any((site) => site.id == id),
        isFalse,
        reason: '$id 不该出现在可展示列表里',
      );
      expect(SourceSite.displayValues.any((site) => site.id == id), isFalse);
      expect(
        store.allowsSource(id),
        isTrue,
        reason: '$id 的历史记录 / 已下载剧集必须仍能播',
      );
    }
    expect(
      SourceSite.displayValues.length,
      SourceSite.values.length - SourceSite.hiddenIds.length,
    );
  });

  testWidgets(
    'source update prevents duplicate submits and can stop without losing cache',
    (tester) async {
      SharedPreferences.setMockInitialValues({});
      final store = LocalStore(await SharedPreferences.getInstance());
      final repository = SourceFixtureRepository()
        ..pending = Completer<SourceStatus>();
      await tester.pumpWidget(
        MaterialApp(
          home: SourcesScreen(repository: repository, store: store),
        ),
      );
      await tester.pumpAndSettle();
      final update = find.byKey(const ValueKey('update-hongguo'));
      await tester.tap(update);
      await tester.pump();
      await tester.tap(update);
      expect(repository.operations, ['hongguo:update']);
      expect(tester.widget<FilledButton>(update).onPressed, isNull);
      repository.pending!.complete(
        SourceStatus.fromJson({
          'source': 'hongguo',
          'count': 3,
          'running': true,
          'stage': '查找新剧',
        }),
      );
      await tester.pump();
      await tester.tap(find.text('停止').first);
      await tester.pumpAndSettle();
      expect(repository.operations, ['hongguo:update', 'hongguo:cancel']);
      expect(find.text('已停止'), findsOneWidget);
      expect(find.text('3 部'), findsWidgets);
      await tester.pumpWidget(const SizedBox.shrink());
      store.dispose();
    },
  );

  testWidgets('clearing one source data asks for confirmation first', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    final repository = ClearFixtureRepository();
    await tester.pumpWidget(
      MaterialApp(
        home: SourcesScreen(repository: repository, store: store),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('红果更多操作'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('清除本机数据'));
    await tester.pumpAndSettle();
    expect(find.text('清除「红果」本机数据？'), findsOneWidget);
    expect(repository.cleared, isEmpty);

    // 取消不清；再次进入并确认才真的清。
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(repository.cleared, isEmpty);
    await tester.tap(find.byTooltip('红果更多操作'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('清除本机数据'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('清除'));
    await tester.pumpAndSettle();
    expect(repository.cleared, ['hongguo']);
    expect(find.textContaining('已清除「红果」'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox.shrink());
    store.dispose();
  });

  testWidgets(
    'source manager requests only the current user permitted compiled sources',
    (tester) async {
      SharedPreferences.setMockInitialValues({
        'profiles': jsonEncode([
          LocalProfile(
            id: 'default',
            name: '管理员',
            admin: true,
            salt: '0' * 32,
            pinHash: '1' * 64,
          ).toJson(),
          const LocalProfile(
            id: 'viewer',
            name: '只看红果',
            sources: ['hongguo'],
            download: false,
          ).toJson(),
        ]),
        'activeProfile': 'viewer',
      });
      final store = LocalStore(await SharedPreferences.getInstance());
      final repository = SourceFixtureRepository();
      await tester.pumpWidget(
        MaterialApp(
          home: SourcesScreen(repository: repository, store: store),
        ),
      );
      await tester.pumpAndSettle();
      expect(repository.statusRequests, ['hongguo']);
      expect(find.byKey(const ValueKey('source-hongguo')), findsOneWidget);
      for (final source in SourceSite.knownValues.skip(1)) {
        expect(find.byKey(ValueKey('source-${source.id}')), findsNothing);
      }
      await tester.pumpWidget(const SizedBox.shrink());
      store.dispose();
    },
  );

  for (final operation in ['check', 'checkCatalog']) {
    testWidgets(
      'source diagnostics remain collapsed through $operation polling and completion',
      (tester) async {
        SharedPreferences.setMockInitialValues({});
        final store = LocalStore(await SharedPreferences.getInstance());
        SourceStatus status(String state, {bool running = false}) =>
            SourceStatus.fromJson({
              'source': 'hongguo',
              'count': 7,
              'operation': operation,
              'running': running,
              'stage': running ? '检测连接' : '检测完成',
              'health': {
                'state': state,
                'checkedAt': '2026-09-21T00:00:00Z',
                'sample': '合成检测剧集',
                'steps': [
                  {
                    'name': '入口与目录',
                    'state': 'ok',
                    'message': '目录可达',
                    'httpStatus': 200,
                  },
                ],
              },
            });
        final repository = SourceFixtureRepository()
          ..statuses['hongguo'] = status('ok')
          ..pending = Completer<SourceStatus>();
        await tester.pumpWidget(
          MaterialApp(
            home: SourcesScreen(repository: repository, store: store),
          ),
        );
        await tester.pumpAndSettle();
        final toggle = find.byKey(const ValueKey('health-toggle-hongguo'));
        final sample = find.text('检测剧集：合成检测剧集');
        expect(toggle, findsOneWidget);
        expect(sample, findsNothing);
        expect(find.byTooltip('复制诊断信息'), findsOneWidget);

        if (operation == 'check') {
          await tester.tap(find.byKey(const ValueKey('check-hongguo')));
        } else {
          await tester.tap(find.byTooltip('红果更多操作'));
          await tester.pumpAndSettle();
          await tester.tap(find.text('仅检测目录'));
        }
        await tester.pump();
        expect(repository.operations, ['hongguo:$operation']);
        expect(sample, findsOneWidget);
        await tester.ensureVisible(toggle);
        await tester.tap(toggle);
        await tester.pump();
        expect(sample, findsNothing);

        final checking = status('checking', running: true);
        repository.statuses['hongguo'] = checking;
        repository.pending!.complete(checking);
        repository.pending = null;
        await tester.pump();
        expect(find.text('检测中'), findsOneWidget);
        expect(sample, findsNothing);

        final requests = repository.statusRequests.length;
        await tester.pump(const Duration(seconds: 2));
        await tester.pump();
        expect(repository.statusRequests.length, greaterThan(requests));
        expect(sample, findsNothing);

        repository.statuses['hongguo'] = status(
          operation == 'check' ? 'ok' : 'catalogOnly',
        );
        await tester.pump(const Duration(seconds: 2));
        await tester.pumpAndSettle();
        expect(
          find.text(operation == 'check' ? '连接检测通过' : '目录正常 · 播放未检测'),
          findsOneWidget,
        );
        expect(sample, findsNothing);

        await tester.tap(toggle);
        await tester.pumpAndSettle();
        expect(sample, findsOneWidget);
        expect(find.text('入口与目录：目录可达'), findsOneWidget);
        await tester.tap(toggle);
        await tester.pumpAndSettle();
        expect(sample, findsNothing);
        await tester.pump(const Duration(seconds: 10));
        await tester.pump();
        expect(sample, findsNothing);
        expect(find.byTooltip('复制诊断信息'), findsOneWidget);
        expect(tester.takeException(), isNull);
        await tester.pumpWidget(const SizedBox.shrink());
        store.dispose();
      },
    );
  }

  testWidgets(
    'source diagnostics distinguish CF playback failure on a narrow screen',
    (tester) async {
      tester.view.physicalSize = const Size(320, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      SharedPreferences.setMockInitialValues({});
      final store = LocalStore(await SharedPreferences.getInstance());
      final repository = SourceFixtureRepository();
      repository.statuses['hongguo'] = SourceStatus.fromJson({
        'source': 'hongguo',
        'count': 7,
        'page': 3,
        'hasMore': true,
        'error': '合成 Cloudflare 验证错误',
        'health': {
          'state': 'failed',
          'checkedAt': '2026-09-19T03:00:00Z',
          'sample': '无图合成数据',
          'steps': [
            {
              'name': '入口与目录',
              'state': 'ok',
              'message': '目录可达',
              'httpStatus': 200,
            },
            {
              'name': '播放地址与播放列表',
              'state': 'failed',
              'message': 'Cloudflare 要求浏览器验证',
              'httpStatus': 403,
              'host': 'example.test',
            },
          ],
        },
      });
      await tester.pumpWidget(
        MaterialApp(
          builder: (context, child) => MediaQuery(
            data: MediaQuery.of(
              context,
            ).copyWith(textScaler: const TextScaler.linear(1.5)),
            child: child!,
          ),
          home: SourcesScreen(repository: repository, store: store),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('检测未通过'), findsOneWidget);
      expect(find.textContaining('HTTP 403'), findsNothing);
      final toggle = find.byKey(const ValueKey('health-toggle-hongguo'));
      // ensureVisible 只是发起滚动，**必须再 pump 一帧**滚动才落地；否则
      // 窄屏 + 1.5 倍字号下 toggle 还在视口外，tap 会打到空处（0.8.20 卡过）。
      await tester.ensureVisible(toggle);
      await tester.pumpAndSettle();
      await tester.tap(toggle);
      await tester.pumpAndSettle();
      expect(find.textContaining('HTTP 403'), findsOneWidget);
      expect(find.textContaining('连接检测通过'), findsNothing);
      // 展开后内容变高，toggle 位置会挪，收起前重新滚一次。
      await tester.ensureVisible(toggle);
      await tester.pumpAndSettle();
      await tester.tap(toggle);
      await tester.pumpAndSettle();
      expect(find.textContaining('HTTP 403'), findsNothing);
      expect(find.textContaining('检测未通过'), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
      store.dispose();
    },
  );

  // 0.8.20：剧集快照改成手动同步。
  //
  // 用户要求"后续全改为手动同步，而不是自动同步，要给出提示，远端站源数据
  // 同步时间"，所以这里守住三件事：① 打开站源管理只读索引（不下载站源文件）；
  // ② 页面上始终有一行远端同步时间；③ 点按钮才真正同步，并广播给首页。
  testWidgets('source manager syncs the remote catalog only when asked', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    final repository = SnapshotFixtureRepository();
    await tester.pumpWidget(
      MaterialApp(home: SourcesScreen(repository: repository, store: store)),
    );
    await tester.pumpAndSettle();
    expect(repository.infoReads, 1);
    expect(repository.syncCalls, 0);
    expect(find.textContaining('远端站源数据：'), findsOneWidget);
    expect(find.textContaining('2 个站源 / 12 部'), findsOneWidget);

    final sync = find.byKey(const ValueKey('sync-catalog-snapshot'));
    await tester.ensureVisible(sync);
    await tester.pumpAndSettle();
    await tester.tap(sync);
    await tester.pumpAndSettle();
    expect(repository.syncCalls, 1);
    // 只同步当前用户启用的站源，别把十几个站源全下下来。
    // 注意别写死 `['hongguo']`：CI 用 `--dart-define=ALL_SOURCES=true` 跑，
    // 那时启用的站源是全部，写死必然红。这里断言"等于 store 里启用的那一批"。
    expect(repository.lastSources, [
      for (final site in store.sources) site.id,
    ]);
    // 索引没有分片时不弹选择框，parts 为空即契约里的"全部"。
    expect(repository.lastParts, isEmpty);
    expect(find.text('选择要同步的分片'), findsNothing);
    expect(repository.catalogUpdates.snapshotRevision, 1);
    expect(find.textContaining('已同步远端剧集'), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
    store.dispose();
  });

  // 0.8.20：远端快照十几个站源、好几 MB，用户常常只想补某一个。
  testWidgets('source manager can sync a single remote source', (tester) async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    final repository = SnapshotFixtureRepository();
    await tester.pumpWidget(
      MaterialApp(home: SourcesScreen(repository: repository, store: store)),
    );
    await tester.pumpAndSettle();
    // 卡片上要能看出远端有这个站源、有多少部，否则用户不知道点下去会得到什么。
    expect(find.textContaining('远端快照：7 部'), findsOneWidget);

    final single = find.byKey(const ValueKey('sync-snapshot-hongguo'));
    await tester.ensureVisible(single);
    await tester.pumpAndSettle();
    await tester.tap(single);
    await tester.pumpAndSettle();
    expect(repository.syncCalls, 1);
    // 关键：只传这一个站源，不是"全部启用站源"。
    expect(repository.lastSources, ['hongguo']);
    expect(find.textContaining('已同步「红果」远端剧集'), findsOneWidget);
    await tester.pumpWidget(const SizedBox.shrink());
    store.dispose();
  });

  // 分片快照：索引带 shards 时同步前先选片，默认全选、底部合计大小，
  // 取消不跑同步；只勾一片时 catalogParts 只传那一片（空 = 全部，
  // 所以一片都不选时确认按钮必须禁用，不能传空列表）。
  testWidgets('shard picker defaults to all and syncs only checked parts', (
    tester,
  ) async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    final repository = SnapshotFixtureRepository()
      ..shards = const [
        CatalogSnapshotShard(
          source: 'hongguo',
          partId: 'part-a',
          label: '分片甲',
          count: 100,
          size: 10485760, // 10 MB
          downloaded: true,
        ),
        CatalogSnapshotShard(
          source: 'hongguo',
          partId: 'part-b',
          label: '分片乙',
          count: 50,
          size: 5242880, // 5 MB
        ),
      ];
    await tester.pumpWidget(
      MaterialApp(home: SourcesScreen(repository: repository, store: store)),
    );
    await tester.pumpAndSettle();

    final sync = find.byKey(const ValueKey('sync-catalog-snapshot'));
    await tester.ensureVisible(sync);
    await tester.pumpAndSettle();
    await tester.tap(sync);
    await tester.pumpAndSettle();
    // 按源分组（组标题是站源名）、每片 label + 条数 + 大小、默认全选合计。
    expect(find.text('选择要同步的分片'), findsOneWidget);
    expect(find.text('红果'), findsWidgets);
    expect(find.text('分片甲'), findsOneWidget);
    expect(find.textContaining('100 条 · 10.0 MB · 已下载'), findsOneWidget);
    expect(find.textContaining('50 条 · 5.00 MB'), findsOneWidget);
    expect(find.textContaining('已选 2 片 · 合计 15.0 MB'), findsOneWidget);

    // 取消：整轮同步不跑。
    await tester.tap(find.byKey(const ValueKey('cancel-catalog-shards')));
    await tester.pumpAndSettle();
    expect(repository.syncCalls, 0);
    expect(find.text('选择要同步的分片'), findsNothing);

    // 再打开，取消勾选乙片：合计跟着变，只同步甲片。
    await tester.tap(sync);
    await tester.pumpAndSettle();
    await tester.tap(
      find.byKey(const ValueKey('catalog-shard-hongguo/part-b')),
    );
    await tester.pumpAndSettle();
    expect(find.textContaining('已选 1 片 · 合计 10.0 MB'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('confirm-catalog-shards')));
    await tester.pumpAndSettle();
    expect(repository.syncCalls, 1);
    expect(repository.lastParts, ['hongguo/part-a']);
    expect(find.textContaining('已同步远端剧集'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox.shrink());
    store.dispose();
  });

  test('snapshot info parses shards and tolerates a missing field', () {
    final info = CatalogSnapshotInfo.fromJson({
      'counts': {'senlin': 3},
      'shards': [
        {
          'source': 'senlin',
          'partId': 'cat-47',
          'label': '示例分类',
          'count': 120,
          'size': 2097152,
          'downloaded': true,
        },
        // 缺 source / partId 的坏行拼不出 catalogParts，必须丢弃。
        {'label': '坏行', 'count': 1, 'size': 1},
        'not-a-map',
      ],
    });
    expect(info.shards, hasLength(1));
    final shard = info.shards.single;
    expect(shard.key, 'senlin/cat-47');
    expect(shard.displayLabel, '示例分类');
    expect(shard.count, 120);
    expect(shard.size, 2097152);
    expect(shard.downloaded, isTrue);

    // 旧原生 / 旧索引没有 shards 字段：兼容为空，走整源同步。
    expect(CatalogSnapshotInfo.fromJson(const {}).shards, isEmpty);
    expect(const CatalogSnapshotInfo().shards, isEmpty);
  });

  test('source display toggle hides from auto-update scope but stays playable',
      () async {
    if (!allSourcesEnabled) return;
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(LocalSnapshot.owns('hiddenSources'), isTrue);
    expect(LocalSnapshot.owns('profile.default.hiddenSources'), isTrue);
    expect(store.sources.map((site) => site.id), contains('hongguo'));

    await store.setSourceVisible('hongguo', false);
    expect(store.isSourceVisible('hongguo'), isFalse);
    expect(store.sources.map((site) => site.id), isNot(contains('hongguo')));
    expect(store.allScopeSources.map((site) => site.id), contains('hongguo'));
    // 隐藏只影响展示与自动更新，历史 / 已下载 / 收藏仍可解析播放。
    expect(store.allowsSource('hongguo'), isTrue);
    expect(store.source, isNot('hongguo'));

    await store.setSourceVisible('hongguo', true);
    expect(store.sources.map((site) => site.id), contains('hongguo'));
  });

  testWidgets('sources screen can hide and re-show a source', (tester) async {
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    final repository = SourceFixtureRepository();
    await tester.pumpWidget(
      MaterialApp(
        home: SourcesScreen(
          repository: repository,
          store: store,
          initialSource: 'hongguo',
        ),
      ),
    );
    await tester.pumpAndSettle();

    final toggle = find.byKey(const ValueKey('toggle-display-hongguo'));
    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(store.sources.map((site) => site.id), isNot(contains('hongguo')));
    expect(find.byKey(const ValueKey('update-hongguo')), findsNothing);
    await tester.ensureVisible(toggle);
    await tester.pumpAndSettle();
    expect(find.textContaining('已设为不展示'), findsOneWidget);

    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(store.sources.map((site) => site.id), contains('hongguo'));
    expect(find.byKey(const ValueKey('update-hongguo')), findsOneWidget);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('hidden source cannot be selected from filter page sources',
      (tester) async {
    if (!allSourcesEnabled) return;
    SharedPreferences.setMockInitialValues({});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSourceVisible('hongguo', false);
    await tester.pumpWidget(
      DuanjuApp(repository: FixtureRepository(), store: store),
    );
    await tester.pumpAndSettle();
    // v8 无首页站源弹窗，站源在筛选页多选：隐藏的红果不出现、无从选中，
    // 未隐藏的 E站仍在列。
    await tester.tap(find.byKey(const ValueKey('bottom-nav-1')));
    await tester.pumpAndSettle();
    expect(find.widgetWithText(FilterChip, '红果'), findsNothing);
    expect(find.widgetWithText(FilterChip, 'E站'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox.shrink());
  });
}
