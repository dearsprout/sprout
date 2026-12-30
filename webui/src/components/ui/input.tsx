import * as React from "react"
import { cn } from "@/lib/utils"
import { glassField } from "./glass"

function Input({ className, type, variant = "default", ...props }: React.ComponentProps<"input"> & { variant?: "default" | "glass" }) {
  return (
    <input
      type={type}
      data-slot="input"
      data-variant={variant}
      className={cn(
        "h-10 w-full min-w-0 rounded-lg border border-stone-300 bg-white px-3 py-1 text-base text-stone-900 transition-colors outline-none placeholder:text-stone-500 focus-visible:border-sky-700 focus-visible:ring-2 focus-visible:ring-sky-700/25 disabled:cursor-not-allowed disabled:bg-stone-100 disabled:opacity-60 aria-invalid:border-rose-600 md:text-sm dark:border-[#484848] dark:bg-[#262626] dark:text-[#f4f4f4] dark:placeholder:text-[#adadad] dark:focus-visible:border-sky-400 dark:focus-visible:ring-sky-400/30 dark:disabled:bg-[#2c2c2e] dark:aria-invalid:border-rose-400",
        variant === "glass" && glassField,
        className
      )}
      {...props}
    />
  )
}

export { Input }
