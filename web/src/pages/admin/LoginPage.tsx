import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { Eye, EyeOff, Loader2, ShieldCheck } from "lucide-react";
import { api } from "@/api/client";
import { AtlasLogo } from "@/components/AtlasLogo";
import { Button } from "@/components/ui/button";
import { Card, CardContent, Input } from "@/components/ui/primitives";

const loginSchema = z.object({
  username: z.string().min(1, "نام کاربری الزامی است"),
  password: z.string().min(1, "رمز عبور الزامی است"),
  totp_code: z.string().optional(),
});

type LoginForm = z.infer<typeof loginSchema>;

export function LoginPage() {
  const navigate = useNavigate();
  const [error, setError] = useState("");
  const [mfaRequired, setMfaRequired] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const {
    register,
    handleSubmit,
    formState: { errors, isSubmitting },
  } = useForm<LoginForm>({
    resolver: zodResolver(loginSchema),
  });

  const onSubmit = async (data: LoginForm) => {
    setError("");
    try {
      await api.post("/auth/login", {
        username: data.username,
        password: data.password,
        totp_code: data.totp_code?.trim() || "",
      });
      // Session is stored in HttpOnly cookie + CSRF cookie (never long-lived localStorage token)
      sessionStorage.setItem("atlasvpn_authed", "1");
      navigate("/");
    } catch (err: any) {
      if (err.response?.data?.mfa_required) {
        setMfaRequired(true);
      }
      setError(err.response?.data?.error || "نام کاربری یا رمز عبور نادرست است");
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <div className="w-full max-w-sm animate-fade-in space-y-6">
        <div className="flex flex-col items-center text-center space-y-3">
          <div className="relative">
            <div className="absolute -inset-3 rounded-full bg-sky-500/15 blur-xl" />
            <AtlasLogo size={54} className="relative" />
          </div>
          <div>
            <h1 className="text-xl font-bold tracking-tight text-white">ورود به Atlas</h1>
            <p className="text-xs text-zinc-500 mt-1">مدیریت یکپارچه سرورها و اشتراک‌ها</p>
          </div>
        </div>

        <Card className="border-white/[0.09] shadow-2xl">
          <CardContent className="p-6">
            <form onSubmit={handleSubmit(onSubmit)} className="space-y-4">
              {error && (
                <div className="animate-fade-in rounded-xl border border-red-500/20 bg-red-500/10 px-3.5 py-2.5 text-xs text-red-400">
                  {error}
                </div>
              )}
              <div className="space-y-1.5">
                <label className="text-xs text-zinc-400">نام کاربری</label>
                <Input {...register("username")} placeholder="admin" dir="ltr" autoComplete="username" />
                {errors.username && <p className="text-xs text-red-400">{errors.username.message}</p>}
              </div>
              <div className="space-y-1.5">
                <label className="text-xs text-zinc-400">رمز عبور</label>
                <div className="relative">
                  <Input
                    type={showPassword ? "text" : "password"}
                    {...register("password")}
                    placeholder="••••••••"
                    dir="ltr"
                    autoComplete="current-password"
                    className="pr-10"
                  />
                  <button
                    type="button"
                    onClick={() => setShowPassword((v) => !v)}
                    className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded-lg p-1.5 text-zinc-500 hover:bg-white/[0.06] hover:text-zinc-200 transition-colors cursor-pointer"
                    aria-label={showPassword ? "مخفی کردن رمز عبور" : "نمایش رمز عبور"}
                  >
                    {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                </div>
                {errors.password && <p className="text-xs text-red-400">{errors.password.message}</p>}
              </div>
              {mfaRequired && (
                <div className="space-y-1.5 animate-fade-in">
                  <label className="flex items-center gap-1.5 text-xs text-sky-400">
                    <ShieldCheck className="h-3.5 w-3.5" />
                    کد ۶ رقمی احراز هویت دومرحله‌ای (TOTP)
                  </label>
                  <Input
                    {...register("totp_code")}
                    placeholder="123456"
                    dir="ltr"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                  />
                </div>
              )}
              <Button type="submit" size="lg" className="w-full mt-2" disabled={isSubmitting}>
                {isSubmitting && <Loader2 className="h-4 w-4 animate-spin" />}
                {isSubmitting ? "در حال ورود..." : "ورود به پنل"}
              </Button>
            </form>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
