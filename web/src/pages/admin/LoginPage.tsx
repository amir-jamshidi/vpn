import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { api } from "@/api/client";
import { AtlasLogo } from "@/components/AtlasLogo";
import { Button } from "@/components/ui/button";
import { Card, CardContent, Input } from "@/components/ui/primitives";

const loginSchema = z.object({
  username: z.string().min(1, "نام کاربری الزامی است"),
  password: z.string().min(1, "رمز عبور الزامی است"),
});

type LoginForm = z.infer<typeof loginSchema>;

export function LoginPage() {
  const navigate = useNavigate();
  const [error, setError] = useState("");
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
      const res = await api.post("/auth/login", data);
      localStorage.setItem("atlasvpn_token", res.data.token);
      navigate("/");
    } catch (err: any) {
      setError(err.response?.data?.error || "نام کاربری یا رمز عبور نادرست است");
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <div className="w-full max-w-sm animate-fade-in space-y-6">
        <div className="flex flex-col items-center text-center space-y-3">
          <AtlasLogo size={54} />
          <div>
            <h1 className="text-xl font-bold tracking-tight text-white">ورود به Atlas</h1>
            <p className="text-xs text-zinc-500 mt-1">مدیریت یکپارچه سرورها و اشتراک‌ها</p>
          </div>
        </div>

        <Card>
          <CardContent className="p-6">
            <form onSubmit={handleSubmit(onSubmit)} className="space-y-4">
              {error && (
                <div className="rounded-xl border border-red-500/20 bg-red-500/10 px-3.5 py-2.5 text-xs text-red-400">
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
                <Input
                  type="password"
                  {...register("password")}
                  placeholder="••••••••"
                  dir="ltr"
                  autoComplete="current-password"
                />
                {errors.password && <p className="text-xs text-red-400">{errors.password.message}</p>}
              </div>
              <Button type="submit" size="lg" className="w-full mt-2" disabled={isSubmitting}>
                {isSubmitting ? "در حال ورود..." : "ورود به پنل"}
              </Button>
            </form>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
