import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  ArrowUp,
  AtSign,
  FilePlus2,
  Folder,
  FolderPlus,
  Loader2,
  Plus,
} from 'lucide-react';
import { isWailsRuntime, LOCAL_HOST_ID, owlApi } from '../../api/client';
import { useOwlStore } from '../../store/useOwlStore';
import type {
  LANRoomAttachment,
  LANSeatRecord,
  Workspace,
  WorkspaceFileEntry,
} from '../../types/owl';
import { basename } from '../../utils/format';
import { isImageFilePath, type AttachedPathRef } from '../../utils/messageRefs';
import { useWindowsIMEFocusRecovery } from '../../utils/useWindowsIMEFocusRecovery';
import { FileTypeIcon } from '../FileTypeIcon';
import {
  AttachmentStrip,
  readFileAsBase64,
  type LightboxImageTarget,
} from '../composer/AttachmentStrip';
import { Badge } from '../ui/badge';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '../ui/dropdown-menu';

interface GroupChatComposerProps {
  roomId: string;
  sessionId: string;
  workspace: Workspace | null;
  seats: LANSeatRecord[];
  disabled?: boolean;
  onPreviewImage: (target: LightboxImageTarget) => void;
  /** Exposes upload handler so outer drop zone in LANRoomView can forward HTML5 dropped files. */
  onRegisterDropHandler?: (fn: (files: File[]) => Promise<void>) => void;
}

type GroupAtOption =
  | { kind: 'seat'; id: string; seat: LANSeatRecord }
  | { kind: 'file'; id: string; entry: WorkspaceFileEntry }
  | { kind: 'browse_files'; id: string }
  | { kind: 'browse_folders'; id: string };

/**
 * Unified group chat composer matching standard ChatWorkspace:
 * - Two-layer floating rounded shell with bound project + staged AttachmentStrip (images/files/folders)
 * - `+` dropdown (Add Files / Add Folders), paste images/files, drag-and-drop, Wails native file drop
 * - Unified `@` autocomplete supporting BOTH group seats (`@arch`) AND project files/folders (`@src/...`)
 */
export const GroupChatComposer: React.FC<GroupChatComposerProps> = ({
  roomId,
  sessionId,
  workspace,
  seats,
  disabled = false,
  onPreviewImage,
  onRegisterDropHandler,
}) => {
  const { t } = useTranslation();
  const activeAppView = useOwlStore((s) => s.activeAppView);
  const activeHostId = useOwlStore((s) => s.activeHostId);
  const pendingDroppedFiles = useOwlStore((s) => s.pendingDroppedFiles);
  const consumePendingDroppedFiles = useOwlStore((s) => s.consumePendingDroppedFiles);
  const setRightPanelTab = useOwlStore((s) => s.setRightPanelTab);
  const setRightPanelOpen = useOwlStore((s) => s.setRightPanelOpen);
  const pushToast = useOwlStore((s) => s.pushToast);
  const pendingMention = useOwlStore((s) => s.pendingLANRoomMention);
  const clearPendingMention = useOwlStore((s) => s.clearLANRoomMention);

  const [input, setInput] = useState('');
  const [cursorPos, setCursorPos] = useState(0);
  const [sending, setSending] = useState(false);
  const [attachedPaths, setAttachedPaths] = useState<AttachedPathRef[]>([]);
  const [uploadingAttachments, setUploadingAttachments] = useState(false);

  const [atFiles, setAtFiles] = useState<WorkspaceFileEntry[]>([]);
  const [loadingAtFiles, setLoadingAtFiles] = useState(false);
  const [menuDismissedKey, setMenuDismissedKey] = useState<string | null>(null);
  const [autocompleteIdx, setAutocompleteIdx] = useState(0);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const isComposingRef = useRef(false);
  const lastCompositionEndRef = useRef(0);
  const menuListRef = useRef<HTMLDivElement | null>(null);

  useWindowsIMEFocusRecovery({
    textareaRef,
    isComposingRef,
    visible: activeAppView === 'workbench' && !disabled,
  });

  useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el || isComposingRef.current) return;
    if (el.value !== input) {
      el.value = input;
    }
  }, [input]);

  const appendAttachmentItems = useCallback((items: AttachedPathRef[]) => {
    if (!items.length) return;
    setAttachedPaths((prev) => {
      const existing = new Set(prev.map((x) => x.path));
      const added: AttachedPathRef[] = [];
      for (const raw of items) {
        const clean = (raw.path || '').trim();
        if (clean && !existing.has(clean)) {
          existing.add(clean);
          added.push({
            path: clean,
            isDir: Boolean(raw.isDir),
            isImage: raw.isImage ?? (!raw.isDir && isImageFilePath(clean)),
          });
        }
      }
      return added.length > 0 ? [...prev, ...added] : prev;
    });
    textareaRef.current?.focus();
  }, []);

  const uploadAndAttachFiles = useCallback(
    async (files: File[]) => {
      if (!files.length || disabled) return;
      const maxBytes = 15 * 1024 * 1024;
      setUploadingAttachments(true);
      try {
        const uploaded: AttachedPathRef[] = [];
        for (const file of files) {
          if (file.size === 0) continue;
          if (file.size > maxBytes) {
            pushToast({
              level: 'warn',
              title: t('chat.attachmentTooLargeTitle'),
              description: t('chat.attachmentTooLargeDesc', { name: file.name || 'file' }),
            });
            continue;
          }
          try {
            const dataBase64 = await readFileAsBase64(file);
            const fallbackExt =
              file.type === 'image/png'
                ? '.png'
                : file.type === 'image/jpeg'
                ? '.jpg'
                : file.type === 'image/webp'
                ? '.webp'
                : file.type === 'image/gif'
                ? '.gif'
                : '';
            const filename = file.name?.trim() || `pasted_${Date.now()}${fallbackExt || '.bin'}`;
            const saved = await owlApi.uploadAttachment({
              session_id: sessionId,
              filename,
              mime_type: file.type || undefined,
              data_base64: dataBase64,
            });
            uploaded.push({
              path: saved.path,
              isDir: false,
              isImage: saved.is_image,
            });
          } catch (err) {
            pushToast({
              level: 'error',
              title: t('chat.attachmentUploadFailed'),
              description: err instanceof Error ? err.message : String(err),
            });
          }
        }
        if (uploaded.length > 0) {
          appendAttachmentItems(uploaded);
        }
      } finally {
        setUploadingAttachments(false);
      }
    },
    [disabled, sessionId, pushToast, t, appendAttachmentItems]
  );

  useEffect(() => {
    onRegisterDropHandler?.(uploadAndAttachFiles);
  }, [onRegisterDropHandler, uploadAndAttachFiles]);

  // Consume native OS drag-and-drop file paths pushed by Wails (and "Attach to Chat" from DetailsPanel File Tree).
  useEffect(() => {
    if (disabled || activeAppView !== 'workbench' || pendingDroppedFiles.length === 0) {
      return;
    }
    const items = consumePendingDroppedFiles();
    if (items.length === 0) return;
    appendAttachmentItems(
      items.map((it) => ({
        path: it.path,
        isDir: it.is_dir,
        isImage: it.is_image,
      }))
    );
  }, [disabled, activeAppView, pendingDroppedFiles, consumePendingDroppedFiles, appendAttachmentItems]);

  const insertSeatMention = useCallback(
    (handle: string, replaceRange?: { start: number; end: number }) => {
      const el = textareaRef.current;
      setInput((prev) => {
        let nextVal = prev;
        let nextCaret = prev.length;
        if (replaceRange) {
          const before = prev.slice(0, replaceRange.start);
          const after = prev.slice(replaceRange.end);
          nextVal = `${before}@${handle} ${after}`;
          nextCaret = before.length + handle.length + 2;
        } else {
          const cursor = el?.selectionStart ?? prev.length;
          const before = prev.slice(0, cursor);
          const after = prev.slice(cursor);
          const replaced = before.replace(/(?:^|\s)@([a-zA-Z0-9._/-]*)$/, (m) => {
            const lead = m.startsWith('@') ? '' : m[0];
            return `${lead}@${handle} `;
          });
          if (replaced !== before) {
            nextVal = replaced + after;
            nextCaret = replaced.length;
          } else {
            const prefix = before && !/\s$/.test(before) ? `${before} ` : before;
            nextVal = `${prefix}@${handle} ${after}`;
            nextCaret = prefix.length + handle.length + 2;
          }
        }
        window.requestAnimationFrame(() => {
          const node = textareaRef.current;
          if (!node) return;
          if (node.value !== nextVal) node.value = nextVal;
          node.focus();
          node.setSelectionRange(nextCaret, nextCaret);
          setCursorPos(nextCaret);
        });
        return nextVal;
      });
      setMenuDismissedKey(null);
      setAutocompleteIdx(0);
    },
    []
  );

  // Honor mention clicks originating from DetailsPanel's GroupRosterPanel.
  useEffect(() => {
    if (!pendingMention || pendingMention.roomId !== roomId) return;
    insertSeatMention(pendingMention.handle);
    clearPendingMention();
  }, [pendingMention, roomId, insertSeatMention, clearPendingMention]);

  // Detect active `@...` trigger at current caret position.
  const activeAtTrigger = useMemo(() => {
    if (disabled) return null;
    const before = input.slice(0, cursorPos);
    const match = before.match(/(?:^|\s)(@([^\s@]*))$/);
    if (!match) return null;
    const token = match[1];
    const query = match[2] ?? '';
    const start = before.length - token.length;
    return { start, end: cursorPos, query, key: `at:${start}:${query}` };
  }, [input, cursorPos, disabled]);

  const showAtMenu = Boolean(activeAtTrigger && activeAtTrigger.key !== menuDismissedKey);

  // Query bound project files when `@` popup is open (matches ChatWorkspace behavior).
  useEffect(() => {
    if (!showAtMenu || !activeAtTrigger || !workspace?.id) {
      setAtFiles([]);
      setLoadingAtFiles(false);
      return;
    }
    let cancelled = false;
    setLoadingAtFiles(true);
    const timer = window.setTimeout(() => {
      void owlApi
        .searchWorkspaceFiles(workspace.id, activeAtTrigger.query, 18)
        .then((entries) => {
          if (!cancelled) setAtFiles(entries);
        })
        .catch(() => {
          if (!cancelled) setAtFiles([]);
        })
        .finally(() => {
          if (!cancelled) setLoadingAtFiles(false);
        });
    }, 100);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [showAtMenu, activeAtTrigger, workspace?.id]);

  const atOptions = useMemo<GroupAtOption[]>(() => {
    if (!showAtMenu || !activeAtTrigger) return [];
    const q = activeAtTrigger.query.toLowerCase();
    const out: GroupAtOption[] = [];

    // 1. Matching group chat seats first
    for (const s of seats) {
      if (
        !q ||
        s.agent_handle.toLowerCase().includes(q) ||
        s.display_name.toLowerCase().includes(q) ||
        s.project_name.toLowerCase().includes(q)
      ) {
        out.push({ kind: 'seat', id: `seat:${s.seat_id}`, seat: s });
      }
    }

    // 2. Matching workspace files & folders
    for (const entry of atFiles) {
      out.push({ kind: 'file', id: `file:${entry.path}`, entry });
    }

    // 3. Local file / folder browse actions
    out.push({ kind: 'browse_files', id: 'browse_files' });
    out.push({ kind: 'browse_folders', id: 'browse_folders' });
    return out;
  }, [showAtMenu, activeAtTrigger, seats, atFiles]);

  useEffect(() => {
    setAutocompleteIdx(0);
  }, [activeAtTrigger?.key]);

  const safeAutocompleteIdx =
    atOptions.length > 0 ? Math.min(autocompleteIdx, atOptions.length - 1) : 0;

  useEffect(() => {
    if (!showAtMenu || atOptions.length === 0) return;
    const activeEl = menuListRef.current?.querySelector<HTMLElement>(
      `[data-autocomplete-idx="${safeAutocompleteIdx}"]`
    );
    activeEl?.scrollIntoView({ block: 'nearest' });
  }, [safeAutocompleteIdx, showAtMenu, atOptions.length]);

  const handleAttachFiles = async () => {
    if (disabled) return;
    try {
      const picked = await owlApi.pickFiles({
        title: t('chat.attachFiles'),
        multiple: true,
      });
      appendAttachmentItems(
        picked.map((p) => ({ path: p, isDir: false, isImage: isImageFilePath(p) }))
      );
    } catch (err) {
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    }
  };

  const handleAttachFolders = async () => {
    if (disabled) return;
    try {
      const picked = await owlApi.pickDirectories({
        title: t('chat.attachFolder'),
        multiple: true,
      });
      appendAttachmentItems(picked.map((p) => ({ path: p, isDir: true, isImage: false })));
    } catch (err) {
      pushToast({
        level: 'warn',
        title: t('sidebar.pickerUnavailable'),
        description: err instanceof Error ? err.message : undefined,
      });
    }
  };

  const applyAtOption = (opt: GroupAtOption) => {
    if (!activeAtTrigger) return;
    if (opt.kind === 'seat') {
      insertSeatMention(opt.seat.agent_handle, {
        start: activeAtTrigger.start,
        end: activeAtTrigger.end,
      });
      return;
    }

    const before = input.slice(0, activeAtTrigger.start);
    const after = input.slice(activeAtTrigger.end);
    const nextInput = before + after;
    const nextCursor = before.length;
    setInput(nextInput);
    setCursorPos(nextCursor);
    setMenuDismissedKey(null);

    if (opt.kind === 'file') {
      appendAttachmentItems([
        {
          path: opt.entry.path,
          isDir: opt.entry.is_dir,
          isImage: !opt.entry.is_dir && isImageFilePath(opt.entry.path),
        },
      ]);
      window.requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (el) {
          el.focus();
          el.setSelectionRange(nextCursor, nextCursor);
        }
      });
      return;
    }
    if (opt.kind === 'browse_files') {
      void handleAttachFiles();
      return;
    }
    if (opt.kind === 'browse_folders') {
      void handleAttachFolders();
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    if (disabled) return;
    const dt = e.clipboardData;
    if (!dt) return;
    const pastedFiles: File[] = [];
    if (dt.items && dt.items.length > 0) {
      for (const item of Array.from(dt.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile();
          if (f) pastedFiles.push(f);
        }
      }
    } else if (dt.files && dt.files.length > 0) {
      pastedFiles.push(...Array.from(dt.files));
    }
    if (pastedFiles.length > 0) {
      e.preventDefault();
      void uploadAndAttachFiles(pastedFiles);
    }
  };

  const handleComposerDrop = (e: React.DragEvent<HTMLDivElement>) => {
    if (disabled) return;
    const dt = e.dataTransfer;
    if (!dt || (!dt.files?.length && !Array.from(dt.types ?? []).includes('Files'))) return;
    e.preventDefault();
    if (isWailsRuntime() && activeHostId === LOCAL_HOST_ID) {
      return;
    }
    const dropped = Array.from(dt.files ?? []);
    if (dropped.length > 0) {
      void uploadAndAttachFiles(dropped);
    }
  };

  const handleSend = async () => {
    const liveInput = textareaRef.current?.value ?? input;
    if (disabled || sending || uploadingAttachments) return;
    if (!liveInput.trim() && attachedPaths.length === 0) return;

    setSending(true);
    try {
      const attachments: LANRoomAttachment[] | undefined =
        attachedPaths.length > 0
          ? attachedPaths.map((item) => ({
              kind: item.isDir
                ? 'folder'
                : item.isImage || isImageFilePath(item.path)
                ? 'image'
                : 'file',
              name: basename(item.path) || item.path,
              local_path: item.path,
              is_dir: item.isDir,
            }))
          : undefined;

      await owlApi.postLANRoomMessage(roomId, liveInput.trim(), attachments);
      isComposingRef.current = false;
      setInput('');
      setCursorPos(0);
      setAttachedPaths([]);
      setMenuDismissedKey(null);
      setAutocompleteIdx(0);
      if (textareaRef.current) {
        textareaRef.current.value = '';
      }
    } catch (err) {
      pushToast({
        level: 'error',
        title: t('lanRoom.sendFailed'),
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="relative z-20 shrink-0 px-4 sm:px-6 pb-4 pt-2">
      <div className="relative mx-auto w-full max-w-[820px]">
        {/* Unified @ Autocomplete Popover (Seats + Workspace Files/Folders + Local Browse) */}
        {showAtMenu && atOptions.length > 0 && (
          <div
            ref={menuListRef}
            className="absolute bottom-full left-0 mb-2 max-h-72 w-full max-w-[440px] overflow-y-auto rounded-xl border border-hairline-strong bg-panel p-1.5 shadow-2xl z-30"
          >
            {atOptions.map((opt, idx) => {
              const selected = idx === safeAutocompleteIdx;
              const prevKind = idx > 0 ? atOptions[idx - 1].kind : null;

              if (opt.kind === 'seat') {
                return (
                  <React.Fragment key={opt.id}>
                    {idx === 0 && (
                      <div className="px-2.5 pt-1 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-ink-muted">
                        {t('lanRoom.atGroupSeats')}
                      </div>
                    )}
                    <button
                      type="button"
                      data-autocomplete-idx={idx}
                      onMouseEnter={() => setAutocompleteIdx(idx)}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        applyAtOption(opt);
                      }}
                      className={`flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                        selected
                          ? 'bg-active text-ink'
                          : 'text-ink-secondary hover:bg-hover'
                      }`}
                    >
                      <div className="flex items-center gap-1.5 truncate">
                        <AtSign className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" />
                        <span className="font-mono font-medium text-ink">
                          {opt.seat.agent_handle}
                        </span>
                        <span className="truncate text-ink-muted">{opt.seat.project_name}</span>
                      </div>
                      <Badge variant="secondary" className="text-[10px] shrink-0">
                        {opt.seat.access_mode === 'readonly'
                          ? t('lanRoom.accessReadOnly')
                          : t('lanRoom.accessReadWrite')}
                      </Badge>
                    </button>
                  </React.Fragment>
                );
              }

              if (opt.kind === 'file') {
                const isFirstFile = prevKind !== 'file';
                return (
                  <React.Fragment key={opt.id}>
                    {isFirstFile && (
                      <>
                        {prevKind !== null && <div className="my-1 border-t border-hairline/70" />}
                        <div className="flex items-center justify-between px-2.5 pt-1 pb-0.5 text-[10px] font-medium uppercase tracking-wider text-ink-muted">
                          <span>
                            {workspace
                              ? t('chat.atGroupWorkspaceFiles', { name: workspace.name })
                              : t('chat.atGroupLocalFiles')}
                          </span>
                          {loadingAtFiles && <span className="font-normal">{t('common.loading')}</span>}
                        </div>
                      </>
                    )}
                    <button
                      type="button"
                      data-autocomplete-idx={idx}
                      onMouseEnter={() => setAutocompleteIdx(idx)}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        applyAtOption(opt);
                      }}
                      className={`flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                        selected
                          ? 'bg-active text-ink'
                          : 'text-ink-secondary hover:bg-hover'
                      }`}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        {opt.entry.is_dir ? (
                          <Folder className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" />
                        ) : (
                          <FileTypeIcon filename={opt.entry.name} className="h-3.5 w-3.5 shrink-0" />
                        )}
                        <span className="font-medium text-ink truncate shrink-0 max-w-[180px]">
                          {opt.entry.name}
                        </span>
                        <span className="font-mono text-[11px] text-ink-muted truncate">
                          {opt.entry.relative_path}
                        </span>
                      </div>
                    </button>
                  </React.Fragment>
                );
              }

              const isFirstBrowse =
                opt.kind === 'browse_files' && prevKind !== null && prevKind !== 'browse_files';
              return (
                <React.Fragment key={opt.id}>
                  {isFirstBrowse && <div className="my-1 border-t border-hairline/70" />}
                  <button
                    type="button"
                    data-autocomplete-idx={idx}
                    onMouseEnter={() => setAutocompleteIdx(idx)}
                    onMouseDown={(e) => {
                      e.preventDefault();
                      applyAtOption(opt);
                    }}
                    className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors ${
                      selected
                        ? 'bg-active text-ink'
                        : 'text-ink-secondary hover:bg-hover'
                    }`}
                  >
                    {opt.kind === 'browse_files' ? (
                      <>
                        <FilePlus2 className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                        <span>{t('chat.atBrowseLocalFiles')}</span>
                      </>
                    ) : (
                      <>
                        <FolderPlus className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                        <span>{t('chat.atBrowseLocalFolders')}</span>
                      </>
                    )}
                  </button>
                </React.Fragment>
              );
            })}
          </div>
        )}

        {/* Two-Layer Floating Rounded Composer Shell (matching standard ChatWorkspace) */}
        <div
          onDragOver={(e) => {
            if (Array.from(e.dataTransfer?.types ?? []).includes('Files')) {
              e.preventDefault();
            }
          }}
          onDrop={handleComposerDrop}
          className="owl-composer-shell rounded-2xl border border-hairline-strong bg-panel/95 p-1.5 shadow-xl backdrop-blur-md"
        >
          {/* Top Context Strip: Bound Project + Unified Staged Attachments (Images / Files / Folders) */}
          {(workspace || attachedPaths.length > 0 || uploadingAttachments) && (
            <div className="flex flex-wrap items-center gap-1.5 px-2 pt-0.5 pb-1.5 text-xs">
              {workspace && (
                <button
                  type="button"
                  onClick={() => {
                    setRightPanelTab('workspace');
                    setRightPanelOpen(true);
                  }}
                  title={workspace.paths?.map((p) => p.path).join('\n')}
                  className="inline-flex items-center gap-1.5 rounded-md px-2 py-0.5 text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
                >
                  <Folder className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                  <span className="font-medium truncate max-w-[180px]">{workspace.name}</span>
                </button>
              )}

              <AttachmentStrip
                attachments={attachedPaths}
                sessionId={sessionId}
                workspaceId={workspace?.id}
                uploading={uploadingAttachments}
                onRemove={(path) => setAttachedPaths((prev) => prev.filter((x) => x.path !== path))}
                onPreviewImage={onPreviewImage}
              />
            </div>
          )}

          {/* Inner Elevated Input Card */}
          <div className="rounded-xl border border-hairline bg-elevated focus-within:border-blue-500/50 transition-colors">
            <div className="grid grid-cols-[minmax(0,1fr)]">
              <div
                aria-hidden="true"
                className="col-start-1 row-start-1 min-w-0 invisible pointer-events-none whitespace-pre-wrap break-words px-3.5 pt-3 pb-1.5 text-[0.94rem] leading-relaxed min-h-[4.2rem] max-h-48 overflow-hidden"
              >
                {input ? `${input}\u200b` : ' \n '}
              </div>
              <textarea
                ref={textareaRef}
                defaultValue={input}
                disabled={disabled}
                rows={2}
                onCompositionStart={() => {
                  isComposingRef.current = true;
                }}
                onCompositionEnd={(e) => {
                  isComposingRef.current = false;
                  lastCompositionEndRef.current = Date.now();
                  const el = e.currentTarget;
                  const val = el.value;
                  setInput(val);
                  setCursorPos(el.selectionStart ?? val.length);
                  setMenuDismissedKey(null);
                }}
                onBlur={(e) => {
                  if (isComposingRef.current) {
                    isComposingRef.current = false;
                    const el = e.currentTarget;
                    setInput(el.value);
                    setCursorPos(el.selectionStart ?? el.value.length);
                  }
                }}
                onChange={(e) => {
                  const el = e.target;
                  const composing =
                    isComposingRef.current ||
                    Boolean((e.nativeEvent as InputEvent | undefined)?.isComposing);
                  if (composing) {
                    return;
                  }
                  const val = el.value;
                  setInput(val);
                  setCursorPos(el.selectionStart ?? val.length);
                  setMenuDismissedKey(null);
                }}
                onSelect={(e) => {
                  if (isComposingRef.current) return;
                  const el = e.currentTarget;
                  setCursorPos(el.selectionStart ?? el.value.length);
                }}
                onKeyUp={(e) => {
                  if (isComposingRef.current) return;
                  const el = e.currentTarget;
                  setCursorPos(el.selectionStart ?? el.value.length);
                }}
                onPaste={handlePaste}
                onKeyDown={(e) => {
                  if (
                    e.nativeEvent.isComposing ||
                    e.keyCode === 229 ||
                    e.key === 'Process' ||
                    isComposingRef.current ||
                    Date.now() - lastCompositionEndRef.current < 120
                  ) {
                    return;
                  }
                  if (showAtMenu && atOptions.length > 0) {
                    if (e.key === 'ArrowDown') {
                      e.preventDefault();
                      setAutocompleteIdx((i) => (Math.min(i, atOptions.length - 1) + 1) % atOptions.length);
                      return;
                    }
                    if (e.key === 'ArrowUp') {
                      e.preventDefault();
                      setAutocompleteIdx(
                        (i) => (Math.min(i, atOptions.length - 1) - 1 + atOptions.length) % atOptions.length
                      );
                      return;
                    }
                    if ((e.key === 'Enter' && !e.shiftKey) || e.key === 'Tab') {
                      e.preventDefault();
                      const opt = atOptions[safeAutocompleteIdx];
                      if (opt) applyAtOption(opt);
                      return;
                    }
                    if (e.key === 'Escape' && activeAtTrigger) {
                      e.preventDefault();
                      setMenuDismissedKey(activeAtTrigger.key);
                      return;
                    }
                  }
                  if (e.key === 'Enter' && !e.shiftKey) {
                    e.preventDefault();
                    void handleSend();
                  }
                }}
                placeholder={
                  disabled ? t('lanRoom.endedInputPlaceholder') : t('lanRoom.inputPlaceholderV2')
                }
                className="col-start-1 row-start-1 min-w-0 w-full h-full resize-none bg-transparent px-3.5 pt-3 pb-1.5 text-[0.94rem] leading-relaxed text-ink placeholder:text-ink-muted focus:outline-none min-h-[4.2rem] max-h-48 overflow-y-auto whitespace-pre-wrap break-words select-text disabled:cursor-not-allowed disabled:opacity-50"
              />
            </div>

            {/* Embedded Composer Footer Toolbar */}
            <div className="flex items-center justify-between gap-2 px-2.5 pb-2 pt-1">
              <div className="flex items-center gap-1 min-w-0 overflow-x-auto">
                {/* + Attach Files / Folders (matches ChatWorkspace!) */}
                {!disabled && (
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        title={t('chat.attachHint')}
                        className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-ink-muted hover:bg-hover hover:text-ink transition-colors"
                      >
                        <Plus className="h-4 w-4" />
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent side="top" align="start" className="w-52">
                      <DropdownMenuItem onClick={() => void handleAttachFiles()}>
                        <FilePlus2 className="h-4 w-4 text-ink-muted" />
                        <span>{t('chat.attachFiles')}</span>
                      </DropdownMenuItem>
                      <DropdownMenuItem onClick={() => void handleAttachFolders()}>
                        <FolderPlus className="h-4 w-4 text-ink-muted" />
                        <span>{t('chat.attachFolder')}</span>
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}

                {/* Quick @seat mention chips */}
                {!disabled &&
                  seats.slice(0, 6).map((s) => (
                    <button
                      key={s.seat_id}
                      type="button"
                      onClick={() => insertSeatMention(s.agent_handle)}
                      className="inline-flex shrink-0 items-center gap-0.5 rounded-md border border-hairline bg-panel/70 px-1.5 py-0.5 font-mono text-[11px] text-ink-secondary hover:border-blue-500/40 hover:bg-blue-500/10 hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
                    >
                      @{s.agent_handle}
                    </button>
                  ))}
              </div>

              <button
                type="button"
                disabled={
                  disabled ||
                  sending ||
                  uploadingAttachments ||
                  (!input.trim() && attachedPaths.length === 0)
                }
                onClick={() => void handleSend()}
                title={t('common.send')}
                aria-label={t('common.send')}
                className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-send text-white hover:brightness-110 disabled:opacity-45 disabled:cursor-not-allowed transition"
              >
                {sending ? (
                  <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                  <ArrowUp className="h-4 w-4 stroke-[2.25]" />
                )}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};
