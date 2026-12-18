import type React from 'react';
import { useSyncExternalStore } from 'react';
import type { ActivePluginSlot } from '../types/owl';

// Aligned with DESIGN.md §9.2: Three-tier UI Slot Architecture + PluginScope reversible DisposeFunc.

export type SlotShape = 'single' | 'list' | 'keyed';
export type SlotTier = 'native' | 'declarative' | 'iframe';

export type SlotID =
  | 'sidebar.apps'
  | 'conversation.header.actions'
  | 'conversation.input.dock'
  | 'chat.messageCard'
  | 'details.tabs'
  | 'statusbar.items'
  | 'settings.pages'
  | 'modal.view';

export const SLOT_SHAPES: Record<SlotID, SlotShape> = {
  'sidebar.apps': 'keyed',
  'conversation.header.actions': 'list',
  'conversation.input.dock': 'list',
  'chat.messageCard': 'keyed',
  'details.tabs': 'keyed',
  'statusbar.items': 'list',
  'settings.pages': 'keyed',
  'modal.view': 'single',
};

export const SLOT_LABELS: Record<SlotID, string> = {
  'sidebar.apps': '左侧应用栏 (sidebar.apps)',
  'conversation.header.actions': '会话顶栏操作 (conversation.header.actions)',
  'conversation.input.dock': '输入框扩展区 (conversation.input.dock)',
  'chat.messageCard': '消息流结构化卡片 (chat.messageCard)',
  'details.tabs': '右侧详情面板 (details.tabs)',
  'statusbar.items': '底部状态栏 (statusbar.items)',
  'settings.pages': '设置中心页面 (settings.pages)',
  'modal.view': '宿主托管弹窗 (modal.view)',
};

export interface SlotContextProps {
  slotId: SlotID;
  sessionId?: string | null;
  workspaceId?: string | null;
  payload?: Record<string, unknown>;
  onCommand?: (command: string, payload?: Record<string, unknown>) => void;
}

export interface DeclarativeSlotSpec {
  kind: 'button' | 'badge' | 'card' | 'status';
  label: string;
  description?: string;
  icon?: string;
  tone?: 'neutral' | 'accent' | 'success' | 'warn' | 'danger';
  command?: string;
  meta?: Record<string, string>;
}

export interface IframeSlotSpec {
  title: string;
  icon?: string;
  url?: string;
  srcDoc?: string;
  keepAlive?: boolean;
  height?: number | string;
}

export interface SlotRegistration {
  id: string;
  pluginId: string;
  slot: SlotID;
  tier: SlotTier;
  key?: string;
  order?: number;
  title?: string;
  // L1: Compiled-in trusted React component (builtin/* & custom/*)
  component?: React.ComponentType<SlotContextProps>;
  // L2: Declarative JSON/Schema control or card rendered natively by host React
  declarative?: DeclarativeSlotSpec;
  // L3: Sandboxed iframe micro-app view with AgentSDK bridge
  iframe?: IframeSlotSpec;
}

export type DisposeFunc = () => void;

type Listener = () => void;

class SlotRegistryImpl {
  private entries = new Map<string, SlotRegistration>();
  private pluginDisposers = new Map<string, Set<DisposeFunc>>();
  private remotePluginIds = new Set<string>();
  private listeners = new Set<Listener>();
  private version = 0;
  private cachedAll: SlotRegistration[] = [];
  private cachedBySlot = new Map<SlotID, SlotRegistration[]>();

  getShape(slot: SlotID): SlotShape {
    return SLOT_SHAPES[slot];
  }

  register(reg: SlotRegistration): DisposeFunc {
    const shape = SLOT_SHAPES[reg.slot];
    // For 'single' slots, newer registration replaces older entry with same slot
    if (shape === 'single') {
      for (const [existingId, existing] of this.entries.entries()) {
        if (existing.slot === reg.slot && existingId !== reg.id) {
          this.entries.delete(existingId);
        }
      }
    }

    this.entries.set(reg.id, reg);
    this.invalidate();

    let disposed = false;
    const dispose: DisposeFunc = () => {
      if (disposed) return;
      disposed = true;
      if (this.entries.delete(reg.id)) {
        this.invalidate();
      }
      this.pluginDisposers.get(reg.pluginId)?.delete(dispose);
    };

    let set = this.pluginDisposers.get(reg.pluginId);
    if (!set) {
      set = new Set();
      this.pluginDisposers.set(reg.pluginId, set);
    }
    set.add(dispose);

    return dispose;
  }

  /**
   * Mirrors backend PluginScope.Dispose(): rolls back all UI slots registered by pluginId
   * in reverse order so unloading/crashing plugins leave zero stale buttons or iframes.
   */
  disposePlugin(pluginId: string): void {
    const set = this.pluginDisposers.get(pluginId);
    if (!set) return;
    const fns = Array.from(set).reverse();
    this.pluginDisposers.delete(pluginId);
    for (const fn of fns) {
      try {
        fn();
      } catch {
        // isolate cleanup failures
      }
    }
  }

  /**
   * Synchronizes backend-governed active runtime plugin slots (from /api/v1/plugins/active-slots
   * and SSE slots.updated). Any disabled/uninstalled plugin is cleanly disposed with zero residue.
   */
  syncRemotePluginSlots(activeSlots: ActivePluginSlot[]): void {
    // 1. Dispose all previously synced remote plugin slots cleanly.
    const prevIds = Array.from(this.remotePluginIds);
    this.remotePluginIds.clear();
    for (const pid of prevIds) {
      this.disposePlugin(pid);
    }

    // 2. Register fresh active slots from enabled running plugins.
    for (const sl of activeSlots) {
      const slotId = sl.slot as SlotID;
      if (!SLOT_SHAPES[slotId]) continue;
      this.remotePluginIds.add(sl.plugin_id);
      this.register({
        id: sl.id,
        pluginId: sl.plugin_id,
        slot: slotId,
        tier: sl.tier,
        key: sl.key || sl.id,
        order: sl.order ?? 80,
        title: sl.title || sl.declarative?.label || sl.iframe?.title || sl.id,
        declarative: sl.declarative,
        iframe: sl.iframe
          ? {
              title: sl.iframe.title || sl.title || sl.id,
              icon: sl.iframe.icon,
              url: sl.iframe.url,
              keepAlive: sl.iframe.keep_alive ?? true,
              height: sl.iframe.height,
            }
          : undefined,
      });
    }
  }

  getEntries(slot: SlotID): SlotRegistration[] {
    let list = this.cachedBySlot.get(slot);
    if (!list) {
      list = Array.from(this.entries.values())
        .filter((e) => e.slot === slot)
        .sort((a, b) => (a.order ?? 100) - (b.order ?? 100) || a.id.localeCompare(b.id));
      this.cachedBySlot.set(slot, list);
    }
    return list;
  }

  getAllRegistrations(): SlotRegistration[] {
    return this.cachedAll;
  }

  subscribe = (listener: Listener): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getVersion = (): number => this.version;

  private invalidate(): void {
    this.version++;
    this.cachedBySlot.clear();
    this.cachedAll = Array.from(this.entries.values()).sort(
      (a, b) =>
        a.slot.localeCompare(b.slot) ||
        (a.order ?? 100) - (b.order ?? 100) ||
        a.id.localeCompare(b.id)
    );
    for (const l of this.listeners) {
      l();
    }
  }
}

export const slotRegistry = new SlotRegistryImpl();

// Register Owl's core built-in L1 slot descriptors so the Slot Inspector accurately reflects the host architecture.
const BUILTIN_L1_SLOTS: SlotRegistration[] = [
  {
    id: 'builtin.sidebar.workbench',
    pluginId: 'builtin/channel-desktop',
    slot: 'sidebar.apps',
    tier: 'native',
    key: 'workbench',
    order: 10,
    title: '对话与任务工作台',
  },
  {
    id: 'builtin.sidebar.memory',
    pluginId: 'builtin/memory',
    slot: 'sidebar.apps',
    tier: 'native',
    key: 'memory',
    order: 20,
    title: '分级记忆工作台',
  },
  {
    id: 'builtin.card.approval',
    pluginId: 'builtin/approval',
    slot: 'chat.messageCard',
    tier: 'native',
    key: 'approval',
    order: 10,
    title: '文件变更与终端审批卡片',
  },
  {
    id: 'builtin.details.jobs',
    pluginId: 'builtin/jobs',
    slot: 'details.tabs',
    tier: 'native',
    key: 'jobs',
    order: 10,
    title: '后台任务与实时终端日志',
  },
  {
    id: 'builtin.details.prompt',
    pluginId: 'builtin/prompt-composer',
    slot: 'details.tabs',
    tier: 'native',
    key: 'prompt',
    order: 20,
    title: '提示词构成检查器',
  },
  {
    id: 'builtin.details.workspace',
    pluginId: 'builtin/workspace',
    slot: 'details.tabs',
    tier: 'native',
    key: 'workspace',
    order: 30,
    title: 'Multi-root 工作区路径与记忆设置',
  },
  {
    id: 'builtin.settings.core',
    pluginId: 'builtin/settings',
    slot: 'settings.pages',
    tier: 'native',
    key: 'core',
    order: 10,
    title: '模型凭证 / 实时运行参数 / 导入导出 / 日志审计',
  },
];

for (const reg of BUILTIN_L1_SLOTS) {
  slotRegistry.register(reg);
}

export function useSlotEntries(slotId: SlotID): SlotRegistration[] {
  return useSyncExternalStore(
    slotRegistry.subscribe,
    () => slotRegistry.getEntries(slotId),
    () => slotRegistry.getEntries(slotId)
  );
}

export function useAllSlotRegistrations(): SlotRegistration[] {
  return useSyncExternalStore(
    slotRegistry.subscribe,
    () => slotRegistry.getAllRegistrations(),
    () => slotRegistry.getAllRegistrations()
  );
}
