import React from 'react';
import { useTranslation } from 'react-i18next';
import { Puzzle } from 'lucide-react';
import { useOwlStore } from '../store/useOwlStore';
import { Button } from './ui/button';
import { Badge } from './ui/badge';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';

export const ModalHost: React.FC = () => {
  const { t } = useTranslation();
  const modal = useOwlStore((s) => s.modal);
  const closeModal = useOwlStore((s) => s.closeModal);

  const handleCancel = () => {
    modal?.onCancel?.();
    closeModal();
  };

  const handleConfirm = () => {
    modal?.onConfirm?.();
    closeModal();
  };

  return (
    <Dialog open={Boolean(modal)} onOpenChange={(open) => !open && handleCancel()}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <div className="flex items-center gap-2 pr-6">
            <DialogTitle>{modal?.title}</DialogTitle>
            {modal?.source && (
              <Badge variant="default" className="font-mono">
                <Puzzle className="h-3 w-3" />
                {modal.source}
              </Badge>
            )}
          </div>
          {modal?.body && (
            <DialogDescription className="pt-2 whitespace-pre-wrap leading-relaxed">
              {modal.body}
            </DialogDescription>
          )}
        </DialogHeader>
        <DialogFooter>
          <Button type="button" variant="secondary" onClick={handleCancel}>
            {modal?.cancelLabel ?? t('common.cancel')}
          </Button>
          <Button
            type="button"
            variant={modal?.danger ? 'destructive' : 'default'}
            onClick={handleConfirm}
          >
            {modal?.confirmLabel ?? t('common.confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
};
