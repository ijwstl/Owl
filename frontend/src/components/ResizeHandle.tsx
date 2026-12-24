import React, { useState } from 'react';

interface ResizeHandleProps {
  /** 'right' resizes a panel on the left of the handle; 'left' resizes a panel on the right of the handle. */
  direction: 'right' | 'left';
  onResize: (deltaX: number) => void;
  ariaLabel?: string;
}

export const ResizeHandle: React.FC<ResizeHandleProps> = ({
  direction,
  onResize,
  ariaLabel = 'Resize panel',
}) => {
  const [dragging, setDragging] = useState(false);

  const handleMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    e.preventDefault();
    let lastX = e.clientX;
    setDragging(true);
    document.body.style.cursor = 'col-resize';
    document.body.style.userSelect = 'none';

    const onMouseMove = (moveEvent: MouseEvent) => {
      const dx = moveEvent.clientX - lastX;
      if (dx === 0) return;
      lastX = moveEvent.clientX;
      onResize(direction === 'right' ? dx : -dx);
    };

    const onMouseUp = () => {
      setDragging(false);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      window.removeEventListener('mousemove', onMouseMove);
      window.removeEventListener('mouseup', onMouseUp);
    };

    window.addEventListener('mousemove', onMouseMove);
    window.addEventListener('mouseup', onMouseUp);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={ariaLabel}
      onMouseDown={handleMouseDown}
      className="group relative z-10 w-0 shrink-0 cursor-col-resize select-none"
    >
      {/* Generous invisible 7px hit target centered on the 1px panel divider */}
      <div
        className={`absolute inset-y-0 -left-[3px] w-[7px] transition-colors ${
          dragging ? 'bg-ink/20' : 'bg-transparent group-hover:bg-ink/10'
        }`}
      />
      {/* Crisp 2px visual indicator on hover / active drag (integer pixel offset to avoid subpixel blur) */}
      <div
        className={`pointer-events-none absolute inset-y-0 -left-px w-[2px] transition-colors ${
          dragging ? 'bg-send' : 'bg-transparent group-hover:bg-hairline-strong'
        }`}
      />
    </div>
  );
};
