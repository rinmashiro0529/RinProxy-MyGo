import { Blocks, FileCode2, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import type { PluginEntry } from "@/bindings/system";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { EmptyState } from "@/components/ui/empty-state";
import { Notice } from "@/components/ui/notice";
import { Sheet, SheetContent } from "@/components/ui/sheet";
import {
  registerInspectorEntityRenderer,
  useInspectorStore,
} from "@/features/inspector/inspector-store";
import { cn } from "@/lib/utils";
import { useAdminStore } from "@/stores/admin-store";
import {
  hasOmniInspectorDock,
  MaskedJsonViewer,
  MonoText,
  SectionErrorBanner,
} from "./admin-shared";

function readMetaString(
  meta: Record<string, unknown> | undefined,
  ...keys: string[]
): string {
  if (!meta) return "";
  for (const key of keys) {
    const val = meta[key];
    if (typeof val === "string" && val.trim()) {
      return val.trim();
    }
  }
  return "";
}

function AdminPluginInspectorBody({ pluginId }: { readonly pluginId: string }) {
  const configCache = useAdminStore((s) => s.pluginConfigById[pluginId]);
  const loadPluginConfig = useAdminStore((s) => s.loadPluginConfig);

  useEffect(() => {
    if (!configCache) {
      void loadPluginConfig(pluginId);
    }
  }, [configCache, loadPluginConfig, pluginId]);

  return (
    <div className="space-y-3" data-testid="admin-plugin-inspector">
      <div className="flex items-center justify-between gap-2">
        <span className="text-caption text-ink-muted">
          配置中的敏感字段已自动隐藏
        </span>
        <Button
          variant="outline"
          size="xs"
          disabled={configCache?.loading}
          onClick={() => void loadPluginConfig(pluginId, true)}
        >
          <RefreshCw
            className={cn("h-3 w-3", configCache?.loading && "animate-spin")}
            aria-hidden="true"
          />
          重新读取
        </Button>
      </div>

      {configCache?.loading && !configCache.data ? (
        <div className="rounded-md border border-line bg-surface p-4 text-control text-ink-secondary">
          正在读取扩展配置…
        </div>
      ) : configCache?.error ? (
        <Notice tone="danger">{configCache.error}</Notice>
      ) : configCache?.data ? (
        <MaskedJsonViewer
          json={configCache.data.maskedJson}
          redactedCount={configCache.data.redactedFieldCount}
          testId="admin-plugin-masked-json"
          bannerTestId="admin-plugin-redaction-banner"
        />
      ) : null}
    </div>
  );
}

export function AdminPluginsSection({ isVisible }: { isVisible: boolean }) {
  const plugins = useAdminStore((s) => s.snapshot.plugins);
  const sectionErrors = useAdminStore((s) => s.snapshot.sectionErrors);
  const pluginConfigById = useAdminStore((s) => s.pluginConfigById);
  const loadPluginConfig = useAdminStore((s) => s.loadPluginConfig);

  const [selectedPlugin, setSelectedPlugin] = useState<PluginEntry | null>(
    null,
  );
  const [dockMounted, setDockMounted] = useState(() => hasOmniInspectorDock());

  useEffect(() => {
    setDockMounted(hasOmniInspectorDock());
    return registerInspectorEntityRenderer("admin-plugin", (id) => (
      <AdminPluginInspectorBody pluginId={id} />
    ));
  }, []);

  const handleInspectPluginConfig = (plugin: PluginEntry) => {
    void loadPluginConfig(plugin.id);
    if (hasOmniInspectorDock()) {
      setDockMounted(true);
      setSelectedPlugin(null);
      useInspectorStore.getState().openWithEntry({
        level: "entity",
        entityKind: "admin-plugin",
        id: plugin.id,
        title: `扩展详情 · ${plugin.id}`,
        subtitle: "原始配置（已隐藏密钥）",
      });
      return;
    }
    setSelectedPlugin(plugin);
  };

  const activeConfigCache = selectedPlugin
    ? pluginConfigById[selectedPlugin.id]
    : undefined;

  return (
    <div className="space-y-4" data-testid="admin-plugins-section">
      <SectionErrorBanner sectionErrors={sectionErrors} keys={["plugins"]} />

      <div className="flex items-center justify-between gap-2">
        <h3 className="text-ui font-semibold text-ink">
          已加载的服务端扩展 ({plugins.length})
        </h3>
      </div>

      <div data-testid="admin-plugins-installed">
        {plugins.length === 0 ? (
          <div className="rounded-md border border-line bg-surface">
            <EmptyState
              icon={<Blocks className="h-5 w-5" />}
              title="暂无已加载的服务端扩展"
              description="服务端当前没有注册任何扩展模块。"
            />
          </div>
        ) : (
          <div className="grid gap-3.5 md:grid-cols-2">
            {plugins.map((plugin) => {
              const version = readMetaString(plugin.metadata, "version");
              const author = readMetaString(plugin.metadata, "author");
              const desc = readMetaString(
                plugin.metadata,
                "description",
                "name",
              );

              return (
                <Card
                  key={plugin.id}
                  data-testid={`admin-plugin-card-${plugin.id}`}
                >
                  <CardHeader className="py-3.5">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <CardTitle className="text-body">{plugin.id}</CardTitle>
                        {version ? (
                          <Badge tone="outline">
                            v{version.replace(/^v/, "")}
                          </Badge>
                        ) : null}
                        <Badge
                          tone={
                            plugin.effectiveEnabled || plugin.enabled
                              ? "ok"
                              : "neutral"
                          }
                        >
                          {plugin.effectiveEnabled
                            ? "生效中"
                            : plugin.enabled
                              ? "已启用"
                              : "已停用"}
                        </Badge>
                        {plugin.registered ? (
                          <Badge tone="outline">已注册</Badge>
                        ) : null}
                      </div>
                      {desc ? <CardDescription>{desc}</CardDescription> : null}
                    </div>

                    <Button
                      variant="outline"
                      size="xs"
                      data-testid={`admin-plugin-config-btn-${plugin.id}`}
                      onClick={() => handleInspectPluginConfig(plugin)}
                    >
                      <FileCode2 className="h-3 w-3" aria-hidden="true" />
                      查看配置
                    </Button>
                  </CardHeader>

                  <CardContent className="space-y-2.5 py-3 text-meta">
                    <div className="flex flex-wrap items-center gap-1.5">
                      {plugin.supportsOauth ? (
                        <Badge tone="active">
                          OAuth：{plugin.oauthProvider || "支持"}
                        </Badge>
                      ) : null}
                      {plugin.supportsQuota ? (
                        <Badge tone="ok">
                          额度查询：{plugin.quotaProvider || "支持"}
                        </Badge>
                      ) : null}
                      <Badge tone="neutral">
                        配置字段 {plugin.configFields.length} 项
                      </Badge>
                      {plugin.menus.length > 0 ? (
                        <Badge tone="neutral">
                          菜单 {plugin.menus.length} 项
                        </Badge>
                      ) : null}
                    </div>

                    {plugin.path ? (
                      <div className="truncate text-caption text-ink-muted">
                        模块路径：<MonoText>{plugin.path}</MonoText>
                      </div>
                    ) : null}
                    {author ? (
                      <div className="text-caption text-ink-muted">
                        维护者：{author}
                      </div>
                    ) : null}

                    {plugin.configFields.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1 pt-1">
                        <span className="text-caption text-ink-muted">
                          声明字段：
                        </span>
                        {plugin.configFields.slice(0, 8).map((field, idx) => {
                          const fieldName =
                            typeof field.name === "string"
                              ? field.name
                              : typeof field.key === "string"
                                ? field.key
                                : `field_${idx + 1}`;
                          return (
                            <Badge key={`${fieldName}-${idx}`} tone="outline">
                              {fieldName}
                            </Badge>
                          );
                        })}
                      </div>
                    ) : null}
                  </CardContent>
                </Card>
              );
            })}
          </div>
        )}
      </div>

      {/* Fallback Sheet when rendered standalone without AppShell inspector dock */}
      <Sheet
        open={Boolean(selectedPlugin && isVisible && !dockMounted)}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) {
            setSelectedPlugin(null);
          }
        }}
      >
        <SheetContent
          data-testid="admin-plugin-inspector"
          className="md:w-[min(94vw,540px)]"
          title={
            selectedPlugin ? `扩展详情 · ${selectedPlugin.id}` : "扩展详情"
          }
          description="配置中的敏感字段已自动隐藏"
          headerActions={
            selectedPlugin ? (
              <Button
                variant="outline"
                size="xs"
                disabled={activeConfigCache?.loading}
                onClick={() => void loadPluginConfig(selectedPlugin.id, true)}
              >
                <RefreshCw
                  className={cn(
                    "h-3 w-3",
                    activeConfigCache?.loading && "animate-spin",
                  )}
                  aria-hidden="true"
                />
                重新读取
              </Button>
            ) : undefined
          }
          closeLabel="关闭扩展详情"
        >
          {selectedPlugin ? (
            activeConfigCache?.loading && !activeConfigCache.data ? (
              <div className="rounded-md border border-line bg-surface p-4 text-control text-ink-secondary">
                正在读取扩展配置…
              </div>
            ) : activeConfigCache?.error ? (
              <Notice tone="danger">{activeConfigCache.error}</Notice>
            ) : activeConfigCache?.data ? (
              <MaskedJsonViewer
                json={activeConfigCache.data.maskedJson}
                redactedCount={activeConfigCache.data.redactedFieldCount}
                testId="admin-plugin-masked-json"
                bannerTestId="admin-plugin-redaction-banner"
              />
            ) : null
          ) : null}
        </SheetContent>
      </Sheet>
    </div>
  );
}
