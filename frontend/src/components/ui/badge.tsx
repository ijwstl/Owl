import * as React from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '../../lib/utils';

const badgeVariants = cva(
  'inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium transition-colors',
  {
    variants: {
      variant: {
        default: 'border-hairline bg-elevated text-ink-secondary',
        outline: 'border-hairline bg-transparent text-ink-secondary',
        secondary: 'border-transparent bg-active text-ink',
        brand: 'owl-tag-brand',
        info: 'owl-tag-info',
        success: 'owl-tag-success',
        warning: 'owl-tag-warning',
        destructive: 'owl-tag-danger',
      },
    },
    defaultVariants: {
      variant: 'default',
    },
  }
);

export interface BadgeProps
  extends React.HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {}

export const Badge: React.FC<BadgeProps> = ({ className, variant, ...props }) => (
  <span className={cn(badgeVariants({ variant }), className)} {...props} />
);
