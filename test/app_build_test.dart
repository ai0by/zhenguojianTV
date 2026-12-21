import 'dart:convert';

import 'package:duanju_app/app_build.dart';
import 'package:duanju_app/core_bridge.dart';
import 'package:duanju_app/local_profiles.dart';
import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const red = FixtureRepository.free;
  const other = FixtureRepository.vip;

  test(
    'edition branding and restored source match the compiled catalog',
    () async {
      SharedPreferences.setMockInitialValues({'source': 'huangdou'});
      final store = LocalStore(await SharedPreferences.getInstance());
      expect(appName, allSourcesEnabled ? '真果鉴TV' : '红果鉴');
      expect(appSlug, allSourcesEnabled ? 'zhenguojian' : 'hongguojian');
      // 0.8.15 第二批：黄豆属于「黑洞」站源，默认关闭 → 不进可展示列表，
      // 于是默认站源回落到列表第一项（红果）。
      // 0.8.25：青空进了 hiddenIds，基准统一用 `displayValues`。
      expect(
        store.sources.length,
        SourceSite.displayValues
            .where((site) => !SourceSite.isBlackhole(site.id))
            .length,
      );
      expect(store.source, 'hongguo');
      // 存档里的 'huangdou' 不会被改写：打开黑洞后能自动回到黄豆。
      expect(store.preferences.getString('source'), 'huangdou');
      store.dispose();
    },
  );

  test('blackhole scope shows only blackhole sources by default', () async {
    SharedPreferences.setMockInitialValues({'source': 'huangdou'});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    // 0.9.0：默认作用域是「普通」，黑洞站源一个都不展示。
    expect(store.sourceScope, SourceScope.normal);
    expect(store.scopeUnlocked, isFalse);
    if (!allSourcesEnabled) {
      // 红果鉴这条分发线只有红果，黑洞作用域对它没有可见影响。
      expect(store.sources.single.id, 'hongguo');
      return;
    }
    expect(store.sources.map((site) => site.id), isNot(contains('huangdou')));
    expect(store.sources.map((site) => site.id), isNot(contains('yeguo')));
    expect(store.sources.map((site) => site.id), isNot(contains('huangguoai')));
    // 权限判定不受影响：作用域只过滤"展示"，历史 / 下载里的剧仍能播。
    expect(store.allowsSource('huangdou'), isTrue);

    // 切到黑洞：**只**看到黑洞站源，普通站源一个都不剩（互斥）。
    await store.setSourceScope(SourceScope.blackhole);
    expect(store.sourceScope, SourceScope.blackhole);
    final blackhole = store.sources.map((site) => site.id).toSet();
    expect(blackhole, SourceSite.blackholeIds);
    expect(blackhole, isNot(contains('hongguo')));
    // 存档里的单选源还是黄豆，切过去之后自动对得上。
    expect(store.source, 'huangdou');

    // 切回普通：不用口令，黑洞站源全部消失。
    await store.setSourceScope(SourceScope.normal);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.sources.map((site) => site.id), isNot(contains('huangdou')));
    expect(store.sources.map((site) => site.id), contains('hongguo'));
  });

  test('blackhole unlock needs the passphrase and is remembered', () async {
    SharedPreferences.setMockInitialValues(const {});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);

    expect(store.sourceScope, SourceScope.normal);
    // 空口令 / 少一位 / 大小写不同：一律不切，也不会把半开的存档写进去。
    expect(await store.unlockBlackhole(''), isFalse);
    expect(await store.unlockBlackhole('github-lxphoslbvqeD'), isFalse);
    expect(await store.unlockBlackhole('Github-LxphoslbvqeDP'), isFalse);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.scopeUnlocked, isFalse);
    // 口令对（前后空格容错）才切过去。
    expect(await store.unlockBlackhole(' github-zhenguojianTV '), isTrue);
    expect(store.sourceScope, SourceScope.blackhole);
    // 解锁位单独落盘：切回普通不该把它清掉。
    expect(store.scopeUnlocked, isTrue);
    await store.setSourceScope(SourceScope.normal);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.scopeUnlocked, isTrue);
  });

  test('legacy blackhole boolean no longer forces blackhole scope', () async {
    // 0.9.2：老存档里存的是布尔 `blackhole: true`。以前会按它把首屏带进
    // 黑洞作用域；用户要求首次进入新版本默认停在普通站源的红果，所以
    // 现在只认新键 `sourceScope`，旧布尔仅用于推断"以前解锁过"。
    // 键必须是**当前 profile** 的 `_key('blackhole')` —— 默认档是裸键。
    SharedPreferences.setMockInitialValues({
      'blackhole': true,
      'source': 'huangju',
    });
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.scopeUnlocked, isTrue);
    expect(store.source, 'hongguo');
    // 写一次新键后自然迁移过去。
    await store.setSourceScope(SourceScope.blackhole);
    expect(store.sourceScope, SourceScope.blackhole);
    await store.setSourceScope(SourceScope.normal);
    expect(store.sourceScope, SourceScope.normal);
  });

  test('0.9.3 easter egg unlock is separate from the passphrase', () async {
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.eggUnlocked, isFalse);
    expect(store.scopeUnlocked, isFalse);
    await store.unlockEgg();
    expect(store.eggUnlocked, isTrue);
    // 触发彩蛋只解锁入口，不代替口令：作用域没变、scopeUnlocked 仍为 false。
    expect(store.scopeUnlocked, isFalse);
    expect(store.sourceScope, SourceScope.normal);
    expect(await store.unlockBlackhole('wrong-passphrase'), isFalse);
    expect(store.sourceScope, SourceScope.normal);
    // 备份带上彩蛋解锁位；导入后仍为已解锁。
    final backup = await store.exportBackup();
    final library = (jsonDecode(backup)['libraries'] as Map)['default'] as Map;
    expect(library['eggUnlocked'], true);
    await store.importBackup(backup);
    expect(store.eggUnlocked, isTrue);
    expect(store.sourceScope, SourceScope.normal);
  });

  test('0.9.3 legacy passphrase unlock implies the egg is unlocked', () async {
    // 升级前已输过口令（scopeUnlocked == true）的老用户自动视为已触发彩蛋，
    // 站源弹窗的切换入口不会凭空消失。
    SharedPreferences.setMockInitialValues({'scopeUnlocked': true});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.eggUnlocked, isTrue);
  });

  test('0.9.3 legacy blackhole boolean implies the egg is unlocked', () async {
    SharedPreferences.setMockInitialValues({'blackhole': true});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    expect(store.eggUnlocked, isTrue);
  });

  test('0.9.3 backup without eggUnlocked restores as unlocked', () async {
    // 老备份没有 eggUnlocked 字段：导入后按「输过口令即已触发」恢复。
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.setSourceScope(SourceScope.blackhole);
    final legacy =
        jsonDecode(await store.exportBackup()) as Map<String, dynamic>;
    final library =
        (legacy['libraries'] as Map)['default'] as Map<String, dynamic>;
    library.remove('eggUnlocked');
    await store.importBackup(jsonEncode(legacy));
    expect(store.eggUnlocked, isTrue);
    expect(store.sourceScope, SourceScope.blackhole);
  });

  test('0.9.3 locking the egg switches back to hongguo and needs the passphrase again', () async {
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    await store.unlockEgg();
    await store.unlockBlackhole(SourceSite.blackholePassword);
    await store.setCatalogSource('jinguo', allSources: true);
    await store.setMultiSources(const ['jinguo', 'huangdou']);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.source, 'jinguo');
    expect(store.catalogView.allSources, isTrue);

    await store.lockEgg();
    expect(store.eggUnlocked, isFalse);
    expect(store.scopeUnlocked, isFalse);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.source, 'hongguo');
    expect(store.multiSources, isEmpty);
    expect(store.catalogView.allSources, isFalse);

    // 锁定后备份按「已锁定」导出，导入后也不会把彩蛋恢复成已解锁。
    final backup = await store.exportBackup();
    final library = (jsonDecode(backup)['libraries'] as Map)['default'] as Map;
    expect(library['eggUnlocked'], false);
    expect(library['scopeUnlocked'], false);
    await store.unlockBlackhole(SourceSite.blackholePassword);
    expect(store.sourceScope, SourceScope.blackhole);
    await store.importBackup(backup);
    expect(store.eggUnlocked, isFalse);
    expect(store.sourceScope, SourceScope.normal);
  });

  test('scope and selection are saved in one commit', () async {
    if (!allSourcesEnabled) return;
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    var notifications = 0;
    store.addListener(() => notifications++);

    await store.setScopeAndSources(
      scope: SourceScope.blackhole,
      source: 'huangju',
      multiSources: const ['huangju', '51duanju'],
    );
    // 0.9.2：作用域 / 解锁位 / 单选源 / 多选集合 / catalogView 一次提交、
    // 一次通知（原来要写 4~5 次整份快照、通知同样多次，切换时明显卡）。
    expect(notifications, 1);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.scopeUnlocked, isTrue);
    expect(store.source, 'huangju');
    expect(store.multiSources, ['huangju', '51duanju']);
    expect(store.catalogView.allSources, isFalse);

    await store.setScopeAndSources(
      scope: SourceScope.normal,
      source: 'hongguo',
    );
    expect(notifications, 2);
    expect(store.sourceScope, SourceScope.normal);
    expect(store.source, 'hongguo');
    expect(store.multiSources, isEmpty);

    // 值没变时不重复写盘、不重复通知。
    await store.setCatalogSource('hongguo', allSources: false);
    await store.setMultiSources(const []);
    expect(notifications, 2);
  });

  test('backup carries the scope and the unlock flag', () async {
    SharedPreferences.setMockInitialValues(const <String, Object>{});
    final store = LocalStore(await SharedPreferences.getInstance());
    addTearDown(store.dispose);
    // 0.9.0：作用域与「是否输过口令」都要随备份走 —— `importBackup`
    // 会整份重建配置，漏了这两项用户换个机子就得重新切、重新输口令。
    await store.setSourceScope(SourceScope.blackhole);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.scopeUnlocked, isTrue);
    final backup = await store.exportBackup();
    final library =
        (jsonDecode(backup)['libraries'] as Map)['default'] as Map;
    expect(library['sourceScope'], 'blackhole');
    expect(library['scopeUnlocked'], true);

    // 先切回普通，再导入备份：应恢复到备份时的黑洞作用域。
    await store.setSourceScope(SourceScope.normal);
    expect(store.sourceScope, SourceScope.normal);
    await store.importBackup(backup);
    expect(store.sourceScope, SourceScope.blackhole);
    expect(store.scopeUnlocked, isTrue);

    // 老备份（没有 sourceScope 字段，只有旧的 blackhole 布尔）：0.9.2 起
    // 默认按普通作用域恢复，旧布尔只用来记住"已解锁过"。
    final legacy = jsonDecode(backup) as Map<String, dynamic>;
    final legacyLibrary =
        (legacy['libraries'] as Map)['default'] as Map<String, dynamic>;
    legacyLibrary.remove('sourceScope');
    legacyLibrary['blackhole'] = true;
    await store.setSourceScope(SourceScope.normal);
    await store.importBackup(jsonEncode(legacy));
    expect(store.sourceScope, SourceScope.normal);
    expect(store.scopeUnlocked, isTrue);
  });

  test(
    'edition filtering preserves favorites and history through backup restore',
    () async {
      final history = [
        for (final drama in [red, other])
          WatchEntry(
            drama: drama,
            episode: 1,
            position: 12,
            duration: 60,
            updatedAt: DateTime(2026, 9, 19),
          ).toJson(),
      ];
      SharedPreferences.setMockInitialValues({
        'source': 'huangdou',
        'favorites': jsonEncode([red.toJson(), other.toJson()]),
        'history': jsonEncode(history),
      });
      final store = LocalStore(await SharedPreferences.getInstance());
      expect(store.favorites.length, allSourcesEnabled ? 2 : 1);
      expect(store.history.length, allSourcesEnabled ? 2 : 1);
      expect(store.isFavorite(other.id), allSourcesEnabled);
      expect(store.watched(other.id) != null, allSourcesEnabled);
      await store.toggleFavorite(red);
      final backup = await store.exportBackup();
      final library =
          (jsonDecode(backup)['libraries'] as Map)['default'] as Map;
      expect((library['favorites'] as List).single['id'], other.id);
      expect(library['history'], hasLength(2));
      await store.importBackup(backup);
      expect(store.preferences.getString('source'), 'huangdou');
      expect(store.history, hasLength(2));
      expect(store.favorites.single.id, other.id);
      store.dispose();
    },
  );

  test(
    'a restored foreign-source profile keeps its identity and permissions',
    () async {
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
            name: '已有用户',
            sources: ['huangdou'],
            download: false,
          ).toJson(),
        ]),
        'activeProfile': 'viewer',
        'profile.viewer.source': 'huangdou',
        // 0.9.2：黄豆是黑洞站源，本用例要验证"存档里的站源能按用户权限
        // 恢复"；老存档的 blackhole 布尔已不再决定作用域，这里直接给新键。
        'profile.viewer.sourceScope': 'blackhole',
      });
      final store = LocalStore(await SharedPreferences.getInstance());
      expect(store.profile.id, 'viewer');
      expect(store.profile.admin, isFalse);
      expect(store.profile.sources, ['huangdou']);
      expect(store.canDownload, isFalse);
      expect(store.source, allSourcesEnabled ? 'huangdou' : '');
      expect(store.allowsSource('hongguo'), isFalse);
      expect(store.allowsSource('huangdou'), allSourcesEnabled);
      store.dispose();
    },
  );

  test(
    'background requests reject unavailable sources before native I/O',
    () async {
      final repository = NativeRepository(background: true);
      final denied = [
        ...SourceSite.knownValues
            .where((source) => !SourceSite.isAvailable(source.id))
            .map((source) => source.id),
        'unknown',
      ];
      for (final source in denied) {
        final drama = Drama(id: '$source:123', source: source, title: '合成数据');
        final episode = Episode({'id': '1'}, 1);
        for (final request in [
          () => repository.catalog(source),
          () => repository.cached(source),
          () => repository.sourceStatus(source),
          () => repository.startSourceJob(source, 'update'),
          () => repository.cancelSourceJob(source),
          () => repository.detail(drama),
          () => repository.cover(drama),
          () => repository.resolve(drama, episode),
          () => repository.resolveOnline(drama, episode),
          () => repository.enqueueDownloads(DramaDetail(drama, [episode]), [
            episode,
          ]),
          () => repository.localPlayback(drama, episode),
        ]) {
          await expectLater(
            request(),
            throwsA(
              isA<AppFailure>().having(
                (error) => error.message,
                'message',
                '当前版本不包含此站源',
              ),
            ),
          );
        }
      }
    },
  );
}
