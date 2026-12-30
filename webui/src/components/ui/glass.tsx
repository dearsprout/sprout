import { cn } from "@/lib/utils";

export const glassSurface = "rounded-full border border-black/12 bg-white/70 shadow-[inset_0_0_0_1px_#ffffffa6,0_2px_8px_#1111120d] backdrop-blur-lg dark:border-white/16 dark:bg-[#262626]/80 dark:shadow-[inset_0_0_0_1px_#ffffff18,0_2px_8px_#0000004d]";
/** The white capsules at the top corners of the desktop chat (聊天, 通话): one soft shadow, no rim. */
export const headerCapsule = "rounded-full border-0 bg-white text-[#111112] shadow-[0_1px_3px_#11111214,0_2px_12px_#11111214] backdrop-blur-none motion-safe:transition-colors hover:bg-[#f7f7f8] dark:bg-[#2a2a2c] dark:text-[#f2f2f4] dark:shadow-[0_2px_12px_#00000059] dark:hover:bg-[#333335]";
/**
 * The name plate looks like glass without being pressable glass: what is behind shows through faintly, with a white
 * light inside the rim and a thin grey line around it. Same as iOS `NameplateSurface`.
 */
export const nameplateSurface = "border-[0.5px] border-black/20 bg-linear-to-b from-white/90 to-white/65 bg-clip-padding shadow-[inset_0_1px_1.5px_#ffffff,inset_0_0_2px_#ffffffcc,0_2px_12px_#00000014] backdrop-blur-[8px] dark:border-white/20 dark:from-[#3a3a3c]/85 dark:to-[#242426]/75 dark:shadow-[inset_0_1px_1.5px_#ffffff4d,inset_0_0_2px_#ffffff1f,0_2px_12px_#00000059]";
export const glassPress = "touch-manipulation motion-safe:transition-[scale,background-color,box-shadow] motion-safe:duration-150 motion-safe:ease-out motion-safe:active:scale-[1.05] motion-safe:data-[glass-pressed]:scale-[1.05] motion-reduce:transition-none";
export const glassFocus = "focus-within:border-black/24 motion-safe:focus-within:scale-[1.025] dark:focus-within:border-white/35";
export const glassField = cn(glassSurface, glassPress, glassFocus, "bg-white backdrop-blur-none dark:bg-[#262626]");
