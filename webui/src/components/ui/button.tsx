import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"
import { Slot } from "radix-ui"
import { glassPress, glassSurface } from "./glass"

const buttonVariants = cva(
  "inline-flex shrink-0 items-center justify-center rounded-lg border border-transparent text-base font-medium whitespace-nowrap transition-colors outline-none select-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-destructive focus-visible:ring-offset-background [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0",
  {
    variants: {
      variant: {
        default: "bg-foreground text-background hover:bg-foreground/90",
        outline: "border-input bg-card text-foreground hover:bg-muted",
        secondary: "bg-muted text-foreground hover:bg-secondary",
        glass: cn(glassSurface, glassPress, "text-foreground hover:bg-white/85 active:bg-white/90 dark:hover:bg-[#333333]/90 dark:active:bg-[#3a3a3a]/95"),
        quiet: "rounded-full border-0 bg-transparent text-muted-foreground hover:bg-secondary aria-expanded:bg-secondary",
        ghost: "text-foreground hover:bg-muted aria-expanded:bg-muted",
        destructive: "bg-rose-50 text-rose-800 hover:bg-rose-100 dark:bg-rose-950/60 dark:text-rose-200 dark:hover:bg-rose-900/70",
        link: "text-link underline-offset-4 hover:underline",
      },
      size: {
        default: "h-(--spacing-control) gap-2 px-3",
        xs: "h-7 gap-1 px-2 text-xs",
        sm: "h-8 gap-1.5 px-2.5",
        lg: "h-11 gap-2 px-4",
        icon: "size-(--spacing-control)",
        "icon-xs": "size-7",
        "icon-sm": "size-8",
        "icon-lg": "size-11",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
)

function Button({
  className,
  variant = "default",
  size = "default",
  asChild = false,
  ...props
}: React.ComponentProps<"button"> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean
  }) {
  const Comp = asChild ? Slot.Root : "button"

  return (
    <Comp
      data-slot="button"
      data-variant={variant}
      data-size={size}
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  )
}

export { Button, buttonVariants }
