import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"
import { Slot } from "radix-ui"
import { glassPress, glassSurface } from "./glass"

const buttonVariants = cva(
  "inline-flex shrink-0 items-center justify-center rounded-lg border border-transparent text-sm font-medium whitespace-nowrap transition-colors outline-none select-none focus-visible:ring-2 focus-visible:ring-sky-700 focus-visible:ring-offset-2 disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-rose-600 dark:focus-visible:ring-sky-400 dark:focus-visible:ring-offset-[#171717] dark:aria-invalid:border-rose-400 [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0",
  {
    variants: {
      variant: {
        default: "bg-[#111112] text-white hover:bg-[#292a2c] dark:bg-[#f4f4f4] dark:text-[#171717] dark:hover:bg-white",
        outline: "border-stone-300 bg-white text-stone-900 hover:bg-stone-100 dark:border-[#484848] dark:bg-[#262626] dark:text-[#f4f4f4] dark:hover:bg-[#303030]",
        secondary: "bg-[#f3f4f5] text-[#111112] hover:bg-[#e9eaeb] dark:bg-[#2c2c2e] dark:text-[#f4f4f4] dark:hover:bg-[#3a3a3a]",
        glass: cn(glassSurface, glassPress, "text-[#111112] hover:bg-white/85 active:bg-white/90 dark:text-[#f4f4f4] dark:hover:bg-[#333333]/90 dark:active:bg-[#3a3a3a]/95"),
        quiet: "rounded-full border-0 bg-transparent text-[#00040996] hover:bg-[#e9eaeb] aria-expanded:bg-[#e9eaeb] dark:text-[#adadad] dark:hover:bg-[#303030] dark:aria-expanded:bg-[#303030]",
        ghost: "text-stone-800 hover:bg-stone-100 aria-expanded:bg-stone-100 dark:text-[#f4f4f4] dark:hover:bg-[#303030] dark:aria-expanded:bg-[#303030]",
        destructive: "bg-rose-50 text-rose-800 hover:bg-rose-100 dark:bg-rose-950/60 dark:text-rose-200 dark:hover:bg-rose-900/70",
        link: "text-sky-800 underline-offset-4 hover:underline dark:text-sky-300",
      },
      size: {
        default: "h-10 gap-2 px-3",
        xs: "h-7 gap-1 px-2 text-xs",
        sm: "h-8 gap-1.5 px-2.5",
        lg: "h-11 gap-2 px-4",
        icon: "size-10",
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
