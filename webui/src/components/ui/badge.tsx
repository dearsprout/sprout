import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"
import { Slot } from "radix-ui"

const badgeVariants = cva(
  "inline-flex h-6 w-fit shrink-0 items-center justify-center gap-1 overflow-hidden rounded-full border border-transparent px-2 py-0.5 text-xs font-medium whitespace-nowrap [&>svg]:size-3",
  {
    variants: {
      variant: {
        default: "bg-[#111112] text-white dark:bg-[#f4f4f4] dark:text-[#171717]",
        secondary: "bg-stone-100 text-stone-800 dark:bg-[#2c2c2e] dark:text-[#f4f4f4]",
        destructive: "bg-rose-100 text-rose-900 dark:bg-rose-950/70 dark:text-rose-200",
        outline: "border-stone-300 bg-white text-stone-800 dark:border-[#484848] dark:bg-[#262626] dark:text-[#f4f4f4]",
        ghost: "text-stone-700 hover:bg-stone-100 dark:text-[#adadad] dark:hover:bg-[#303030]",
        link: "text-emerald-900 underline-offset-4 hover:underline dark:text-emerald-300",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  }
)

function Badge({
  className,
  variant = "default",
  asChild = false,
  ...props
}: React.ComponentProps<"span"> &
  VariantProps<typeof badgeVariants> & { asChild?: boolean }) {
  const Comp = asChild ? Slot.Root : "span"

  return (
    <Comp
      data-slot="badge"
      data-variant={variant}
      className={cn(badgeVariants({ variant }), className)}
      {...props}
    />
  )
}

export { Badge, badgeVariants }
