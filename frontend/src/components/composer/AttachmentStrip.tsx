import React from 'react';
import { useTranslation } from 'react-i18next';
import { Folder, X } from 'lucide-react';
import { owlApi } from '../../api/client';
import { basename } from '../../utils/format';
import { isImageFilePath, type AttachedPathRef } from '../../utils/messageRefs';
import { FileTypeIcon } from '../FileTypeIcon';
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '../ui/dialog';

export function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const result = typeof reader.result === 'string' ? reader.result : '';
      const commaIdx = result.indexOf(',');
      resolve(commaIdx >= 0 ? result.slice(commaIdx + 1) : result);
    };
    reader.onerror = () => reject(reader.error ?? new Error('Failed to read file'));
    reader.readAsDataURL(file);
  });
}

export interface LightboxImageTarget {
  url: string;
  name: string;
  path?: string;
}

interface AttachmentStripProps {
  attachments: AttachedPathRef[];
  sessionId?: string;
  workspaceId?: string;
  uploading?: boolean;
  onRemove: (path: string) => void;
  onPreviewImage?: (target: LightboxImageTarget) => void;
}

/**
 * Reusable staged attachment strip rendering image thumbnails, file chips (with FileTypeIcon),
 * and folder chips consistently across standard ChatWorkspace and GroupChatComposer.
 */
export const AttachmentStrip: React.FC<AttachmentStripProps> = ({
  attachments,
  sessionId,
  workspaceId,
  uploading = false,
  onRemove,
  onPreviewImage,
}) => {
  const { t } = useTranslation();

  if (attachments.length === 0 && !uploading) {
    return null;
  }

  return (
    <>
      {attachments.map((item) => {
        const isImg = !item.isDir && (item.isImage || isImageFilePath(item.path));
        const label = basename(item.path) || item.path;

        if (isImg) {
          const thumbUrl = owlApi.attachmentFileUrl(item.path, {
            sessionId,
            workspaceId,
          });
          return (
            <span
              key={item.path}
              title={item.path}
              className="group relative inline-flex items-center gap-1.5 rounded-lg border border-hairline bg-elevated pl-1 pr-1.5 py-0.5 text-xs text-ink max-w-[220px]"
            >
              <button
                type="button"
                onClick={() => onPreviewImage?.({ url: thumbUrl, name: label, path: item.path })}
                className="h-7 w-7 overflow-hidden rounded border border-hairline/70 shrink-0 bg-panel"
              >
                <img
                  src={thumbUrl}
                  alt={label}
                  className="h-full w-full object-cover block"
                />
              </button>
              <span className="truncate font-mono text-[11px]">{label}</span>
              <button
                type="button"
                onClick={() => onRemove(item.path)}
                className="text-ink-muted hover:text-rose-400 transition-colors shrink-0"
                aria-label={t('common.delete')}
              >
                <X className="h-3 w-3" />
              </button>
            </span>
          );
        }

        return (
          <span
            key={item.path}
            title={item.path}
            className="inline-flex items-center gap-1.5 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-xs text-ink max-w-[220px]"
          >
            {item.isDir ? (
              <Folder className="h-3 w-3 shrink-0 text-blue-600 dark:text-blue-400" />
            ) : (
              <FileTypeIcon filename={label} className="h-3 w-3 shrink-0" />
            )}
            <span className="truncate font-mono">{label}</span>
            <button
              type="button"
              onClick={() => onRemove(item.path)}
              className="text-ink-muted hover:text-rose-400 transition-colors shrink-0"
              aria-label={t('common.delete')}
            >
              <X className="h-3 w-3" />
            </button>
          </span>
        );
      })}

      {uploading && (
        <span className="inline-flex items-center gap-1 rounded-md border border-hairline bg-elevated px-2 py-0.5 text-[11px] text-ink-muted">
          {t('chat.uploadingAttachment')}
        </span>
      )}
    </>
  );
};

interface ImageLightboxModalProps {
  image: LightboxImageTarget | null;
  onClose: () => void;
}

export const ImageLightboxModal: React.FC<ImageLightboxModalProps> = ({ image, onClose }) => {
  return (
    <Dialog open={Boolean(image)} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-w-4xl space-y-2">
        <DialogHeader>
          <DialogTitle className="truncate pr-8 text-sm font-mono">{image?.name}</DialogTitle>
        </DialogHeader>
        {image && (
          <div className="owl-media-checkerboard flex max-h-[75vh] items-center justify-center overflow-auto rounded-xl border border-hairline p-2">
            <img
              src={image.url}
              alt={image.name}
              className="max-h-[72vh] max-w-full rounded object-contain"
            />
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
};
