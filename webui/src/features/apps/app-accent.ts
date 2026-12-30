import { createContext, useContext } from "react";

export const AppAccent = createContext("");
export const useAppAccent = () => useContext(AppAccent);
